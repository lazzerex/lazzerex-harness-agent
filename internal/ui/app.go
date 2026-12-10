package ui

import (
	"context"
	"io"
	"strings"
	"sync"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

const (
	elapsedTickInterval = 100 * time.Millisecond
	shutdownWaitTimeout = 2 * time.Second
	maxStreamBufBytes   = 1 << 20
	defaultTermHeight   = 24
	idlePlaceholder     = "Message…"
	runningPlaceholder  = "Working… (input blocked)"
	idleStatusHint      = "Enter send · Ctrl+J newline · /help"
	runningStatusHint   = "Esc/Ctrl+C cancel"
)

type AppState int

const (
	StateIdle AppState = iota
	StateRunning
	StateApproval
)

type AppEventKind int

const (
	AppEventStatus AppEventKind = iota
	AppEventTextDelta
	AppEventTextEnd
	AppEventTextFallback
	AppEventToolResult
	AppEventNotice
	AppEventPrint
	AppEventError
	AppEventCancelled
	AppEventApproval
	AppEventExec
	AppEventTurnDone
)

type AppEvent struct {
	Kind       AppEventKind
	Text       string
	EmptyReply bool
	Tool       *ToolBlock
	Notice     NoticeLevel
	Approval   *ApprovalPrompt
	Meta       PromptMeta
	ShouldExit bool
	ExecFn     func(in io.Reader, out io.Writer) error
	ExecDone   chan error
}

type AppSubmitFunc func(ctx context.Context, input string, emit func(AppEvent)) (PromptMeta, bool)

type appEventMsg struct {
	runID int
	ev    AppEvent
}

type elapsedTickMsg struct {
	runID  int
	tickID int
	at     time.Time
}

type execFinishedMsg struct {
	runID int
}

type AppModel struct {
	ctx             context.Context
	state           AppState
	composer        ComposerModel
	spinner         spinner.Model
	theme           Theme
	meta            PromptMeta
	width           int
	termHeight      int
	status          string
	runStart        time.Time
	elapsed         time.Duration
	streamBuf       []byte
	cancelPending   bool
	execActive      bool
	pendingApproval *ApprovalPrompt
	approvalArmed   bool
	approvalSeq     int
	exitHint        bool
	quitting        bool
	runSeq          int
	tickSeq         int
	turnCancel      context.CancelFunc
	turnWG          *sync.WaitGroup
	eventCh         chan AppEvent
	stopCh          chan struct{}
	onSubmit        AppSubmitFunc
}

func NewAppModel(ctx context.Context, theme Theme, meta PromptMeta, width int, onSubmit AppSubmitFunc) AppModel {
	if ctx == nil {
		ctx = context.Background()
	}
	w := ClampComposerWidth(width)
	spStyle := lipgloss.NewStyle()
	if theme.Color {
		spStyle = spStyle.Foreground(lipgloss.Color("6"))
	}
	sp := spinner.New(
		spinner.WithSpinner(spinner.MiniDot),
		spinner.WithStyle(spStyle),
	)
	return AppModel{
		ctx:        ctx,
		state:      StateIdle,
		composer:   NewComposerModel(theme, meta, w, nil),
		spinner:    sp,
		theme:      theme,
		meta:       meta,
		width:      w,
		termHeight: defaultTermHeight,
		turnWG:     &sync.WaitGroup{},
		stopCh:     make(chan struct{}),
		onSubmit:   onSubmit,
	}
}

func (m AppModel) State() AppState      { return m.state }
func (m AppModel) ExitHint() bool       { return m.exitHint }
func (m AppModel) CancelPending() bool  { return m.cancelPending }
func (m AppModel) Quitting() bool       { return m.quitting }
func (m AppModel) Status() string       { return m.status }
func (m AppModel) InputValue() string   { return m.composer.Value() }
func (m AppModel) Width() int           { return m.width }
func (m AppModel) StreamBuffer() string { return string(m.streamBuf) }
func (m AppModel) ApprovalArmed() bool  { return m.approvalArmed }

func (m AppModel) Init() tea.Cmd {
	return nil
}

func (m *AppModel) appendStream(delta string) {
	if delta == "" {
		return
	}
	rem := maxStreamBufBytes - len(m.streamBuf)
	if rem <= 0 {
		return
	}
	if len(delta) > rem {
		delta = delta[:rem]
	}
	m.streamBuf = append(m.streamBuf, delta...)
}

func (m *AppModel) takeStream() string {
	if len(m.streamBuf) == 0 {
		return ""
	}
	s := string(m.streamBuf)
	m.streamBuf = nil
	return s
}

func elapsedTickCmd(runID, tickID int) tea.Cmd {
	return tea.Tick(elapsedTickInterval, func(t time.Time) tea.Msg {
		return elapsedTickMsg{runID: runID, tickID: tickID, at: t}
	})
}

func (m *AppModel) nextElapsedTickCmd() tea.Cmd {
	m.tickSeq++
	return elapsedTickCmd(m.runSeq, m.tickSeq)
}

func waitForEventCmd(runID int, ch <-chan AppEvent) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return appEventMsg{runID: runID, ev: AppEvent{Kind: AppEventTurnDone}}
		}
		return appEventMsg{runID: runID, ev: ev}
	}
}

func (m *AppModel) startTurn(input string) tea.Cmd {
	m.composer.AddHistory(input)
	m.composer.ResetInput()
	m.composer.SetPlaceholder(runningPlaceholder)
	m.composer.Blur()

	m.state = StateRunning
	m.status = "Thinking…"
	m.runStart = time.Now()
	m.elapsed = 0
	m.streamBuf = nil
	m.cancelPending = false
	m.exitHint = false
	m.runSeq++

	runID := m.runSeq
	turnCtx, cancel := context.WithCancel(m.ctx)
	m.turnCancel = cancel

	eventCh := make(chan AppEvent, 64)
	m.eventCh = eventCh
	stopCh := m.stopCh
	onSubmit := m.onSubmit
	fallbackMeta := m.meta
	wg := m.turnWG

	if wg != nil {
		wg.Add(1)
	}
	go func() {
		if wg != nil {
			defer wg.Done()
		}
		emit := func(ev AppEvent) {
			select {
			case eventCh <- ev:
			case <-stopCh:
			}
		}
		meta := fallbackMeta
		shouldExit := false
		if onSubmit != nil {
			meta, shouldExit = onSubmit(turnCtx, input, emit)
		}
		emit(AppEvent{
			Kind:       AppEventTurnDone,
			Meta:       meta,
			ShouldExit: shouldExit,
		})
	}()

	submitted := FormatUserTurn(m.theme, input, m.width)
	var eventLoop tea.Cmd
	if submitted != "" {
		eventLoop = tea.Sequence(tea.Println(submitted), waitForEventCmd(runID, eventCh))
	} else {
		eventLoop = waitForEventCmd(runID, eventCh)
	}
	return tea.Batch(m.spinner.Tick, m.nextElapsedTickCmd(), eventLoop)
}

func (m *AppModel) cancelActiveTurn() {
	if m.cancelPending {
		return
	}
	m.cancelPending = true
	m.status = "Cancelling…"
	if m.turnCancel != nil {
		m.turnCancel()
	}
}

func (m AppModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = ClampComposerWidth(msg.Width)
		if msg.Height > 0 {
			m.termHeight = msg.Height
		}
		m.composer.SetWidth(m.width)
		return m, nil

	case spinner.TickMsg:
		if m.state != StateRunning || m.execActive {
			return m, nil
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case elapsedTickMsg:
		if m.state != StateRunning || m.execActive || msg.runID != m.runSeq || msg.tickID != m.tickSeq {
			return m, nil
		}
		m.elapsed = time.Since(m.runStart)
		return m, elapsedTickCmd(m.runSeq, m.tickSeq)

	case execFinishedMsg:
		if m.state != StateRunning || msg.runID != m.runSeq {
			return m, nil
		}
		m.execActive = false
		return m, tea.Batch(m.spinner.Tick, m.nextElapsedTickCmd(), waitForEventCmd(m.runSeq, m.eventCh))

	case approvalArmedMsg:
		if m.state != StateApproval || msg.runID != m.runSeq || msg.approvalID != m.approvalSeq {
			return m, nil
		}
		m.approvalArmed = true
		return m, nil

	case appEventMsg:
		return m.handleAppEvent(msg)

	case tea.PasteMsg:
		if m.state != StateIdle {
			return m, nil
		}
		m.exitHint = false
		next, cmd := m.composer.Update(msg)
		m.composer = next.(ComposerModel)
		return m, cmd

	case tea.KeyPressMsg:
		switch m.state {
		case StateRunning:
			switch msg.String() {
			case "esc", "ctrl+c":
				m.cancelActiveTurn()
			}
			return m, nil
		case StateApproval:
			return m.handleApprovalKey(msg)
		}
		return m.handleIdleKey(msg)
	}

	if m.state == StateIdle {
		next, cmd := m.composer.Update(msg)
		m.composer = next.(ComposerModel)
		return m, cmd
	}
	return m, nil
}

func (m AppModel) handleIdleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		if m.composer.Value() != "" {
			m.composer.ResetInput()
			m.exitHint = false
			return m, nil
		}
		if m.exitHint {
			m.quitting = true
			return m, tea.Quit
		}
		m.exitHint = true
		return m, nil

	case "ctrl+d":
		if m.composer.Value() == "" {
			m.quitting = true
			return m, tea.Quit
		}

	case "esc":
		m.exitHint = false
		return m, nil

	case "enter", "ctrl+m":
		if msg.Key().Mod == 0 {
			m.exitHint = false
			val, ok := m.composer.ResolveSubmit()
			if !ok {
				return m, nil
			}
			cmd := m.startTurn(val)
			return m, cmd
		}
	}

	m.exitHint = false
	next, cmd := m.composer.Update(msg)
	m.composer = next.(ComposerModel)
	return m, cmd
}

func (m AppModel) handleAppEvent(msg appEventMsg) (tea.Model, tea.Cmd) {
	if msg.runID != m.runSeq {
		return m, nil
	}
	ev := msg.ev
	nextEvent := waitForEventCmd(m.runSeq, m.eventCh)

	switch ev.Kind {
	case AppEventStatus:
		if !m.cancelPending && ev.Text != "" {
			m.status = ev.Text
		}
		return m, nextEvent

	case AppEventTextDelta:
		m.appendStream(ev.Text)
		return m, nextEvent

	case AppEventTextEnd:
		text := m.takeStream()
		if text == "" {
			return m, nextEvent
		}
		return m, tea.Sequence(tea.Println(FormatAssistantTurn(m.theme, text, false, m.width)), nextEvent)

	case AppEventTextFallback:
		return m, tea.Sequence(tea.Println(FormatAssistantTurn(m.theme, ev.Text, ev.EmptyReply, m.width)), nextEvent)

	case AppEventToolResult:
		if ev.Tool == nil {
			return m, nextEvent
		}
		return m, tea.Sequence(tea.Println(FormatToolBlock(m.theme, *ev.Tool)), nextEvent)

	case AppEventNotice:
		line := FormatNotice(m.theme, ev.Notice, ev.Text)
		if line == "" {
			return m, nextEvent
		}
		return m, tea.Sequence(tea.Println(line), nextEvent)

	case AppEventPrint:
		line := strings.TrimRight(ev.Text, "\n")
		if line == "" {
			return m, nextEvent
		}
		return m, tea.Sequence(tea.Println(line), nextEvent)

	case AppEventError:
		var lines []string
		if partial := m.takeStream(); partial != "" {
			lines = append(lines, FormatAssistantLive(m.theme, partial, m.width))
		}
		if errLine := FormatError(m.theme, ev.Text); errLine != "" {
			lines = append(lines, errLine)
		}
		if len(lines) == 0 {
			return m, nextEvent
		}
		return m, tea.Sequence(tea.Println(strings.Join(lines, "\n")), nextEvent)

	case AppEventCancelled:
		var lines []string
		if partial := m.takeStream(); partial != "" {
			lines = append(lines, FormatAssistantLive(m.theme, partial, m.width))
		}
		lines = append(lines, FormatCancelled(m.theme))
		return m, tea.Sequence(tea.Println(strings.Join(lines, "\n")), nextEvent)

	case AppEventApproval:
		return m.handleApprovalEvent(ev.Approval, nextEvent)

	case AppEventExec:
		m.execActive = true
		execCmd := tea.Exec(&funcExecCommand{fn: ev.ExecFn}, func(err error) tea.Msg {
			if ev.ExecDone != nil {
				ev.ExecDone <- err
			}
			return execFinishedMsg{runID: msg.runID}
		})
		if partial := m.takeStream(); partial != "" {
			return m, tea.Sequence(tea.Println(FormatAssistantTurn(m.theme, partial, false, m.width)), execCmd)
		}
		return m, execCmd

	case AppEventTurnDone:
		return m.finishTurn(ev)
	}

	return m, nextEvent
}

func (m AppModel) finishTurn(ev AppEvent) (tea.Model, tea.Cmd) {
	if m.pendingApproval != nil {
		sendApprovalDecision(m.pendingApproval, ApprovalDenied)
		m.pendingApproval = nil
	}
	m.approvalArmed = false
	if m.turnCancel != nil {
		m.turnCancel()
		m.turnCancel = nil
	}
	m.eventCh = nil
	if ev.Meta.Model != "" || ev.Meta.Workdir != "" || ev.Meta.Mode != "" {
		m.meta = ev.Meta
		m.composer.SetMeta(ev.Meta)
	}
	var leftover string
	if partial := m.takeStream(); partial != "" {
		leftover = FormatAssistantTurn(m.theme, partial, false, m.width)
	}
	if ev.ShouldExit {
		m.quitting = true
		if leftover != "" {
			return m, tea.Sequence(tea.Println(leftover), tea.Quit)
		}
		return m, tea.Quit
	}
	m.state = StateIdle
	m.cancelPending = false
	m.execActive = false
	m.status = ""
	m.composer.SetPlaceholder(idlePlaceholder)
	m.composer.Focus()
	if leftover != "" {
		return m, tea.Println(leftover)
	}
	return m, nil
}

package ui

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

const (
	elapsedTickInterval = 100 * time.Millisecond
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
)

type AppEventKind int

const (
	AppEventStatus AppEventKind = iota
	AppEventTextDelta
	AppEventTextEnd
	AppEventTextFallback
	AppEventPrint
	AppEventError
	AppEventCancelled
	AppEventExec
	AppEventTurnDone
)

type AppEvent struct {
	Kind       AppEventKind
	Text       string
	EmptyReply bool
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
	runID int
	at    time.Time
}

type execFinishedMsg struct {
	runID int
}

type funcExecCommand struct {
	fn  func(in io.Reader, out io.Writer) error
	in  io.Reader
	out io.Writer
}

func (c *funcExecCommand) Run() error            { return c.fn(c.in, c.out) }
func (c *funcExecCommand) SetStdin(r io.Reader)  { c.in = r }
func (c *funcExecCommand) SetStdout(w io.Writer) { c.out = w }
func (c *funcExecCommand) SetStderr(io.Writer)   {}

type AppModel struct {
	ctx           context.Context
	state         AppState
	composer      ComposerModel
	spinner       spinner.Model
	theme         Theme
	meta          PromptMeta
	width         int
	termHeight    int
	status        string
	runStart      time.Time
	elapsed       time.Duration
	streamBuf     string
	cancelPending bool
	execActive    bool
	exitHint      bool
	quitting      bool
	runSeq        int
	turnCancel    context.CancelFunc
	eventCh       chan AppEvent
	stopCh        chan struct{}
	onSubmit      AppSubmitFunc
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
func (m AppModel) StreamBuffer() string { return m.streamBuf }

func (m AppModel) Init() tea.Cmd {
	return nil
}

func elapsedTickCmd(runID int) tea.Cmd {
	return tea.Tick(elapsedTickInterval, func(t time.Time) tea.Msg {
		return elapsedTickMsg{runID: runID, at: t}
	})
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
	m.streamBuf = ""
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

	go func() {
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

	submitted := FormatSubmittedPrompt(m.theme, input, m.width)
	var eventLoop tea.Cmd
	if submitted != "" {
		eventLoop = tea.Sequence(tea.Println(submitted), waitForEventCmd(runID, eventCh))
	} else {
		eventLoop = waitForEventCmd(runID, eventCh)
	}
	return tea.Batch(m.spinner.Tick, elapsedTickCmd(runID), eventLoop)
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
		if m.state != StateRunning || m.execActive || msg.runID != m.runSeq {
			return m, nil
		}
		m.elapsed = time.Since(m.runStart)
		return m, elapsedTickCmd(m.runSeq)

	case execFinishedMsg:
		if m.state != StateRunning || msg.runID != m.runSeq {
			return m, nil
		}
		m.execActive = false
		return m, tea.Batch(m.spinner.Tick, elapsedTickCmd(m.runSeq), waitForEventCmd(m.runSeq, m.eventCh))

	case appEventMsg:
		return m.handleAppEvent(msg)

	case tea.PasteMsg:
		if m.state == StateRunning {
			return m, nil
		}
		m.exitHint = false
		next, cmd := m.composer.Update(msg)
		m.composer = next.(ComposerModel)
		return m, cmd

	case tea.KeyPressMsg:
		if m.state == StateRunning {
			switch msg.String() {
			case "esc", "ctrl+c":
				m.cancelActiveTurn()
			}
			return m, nil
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
		m.streamBuf += ev.Text
		return m, nextEvent

	case AppEventTextEnd:
		if m.streamBuf == "" {
			return m, nextEvent
		}
		formatted := formatAssistantReply(m.theme, m.streamBuf, false, m.width)
		m.streamBuf = ""
		return m, tea.Sequence(tea.Println(formatted), nextEvent)

	case AppEventTextFallback:
		formatted := formatAssistantReply(m.theme, ev.Text, ev.EmptyReply, m.width)
		return m, tea.Sequence(tea.Println(formatted), nextEvent)

	case AppEventPrint:
		line := strings.TrimRight(ev.Text, "\n")
		if line == "" {
			return m, nextEvent
		}
		return m, tea.Sequence(tea.Println(line), nextEvent)

	case AppEventError:
		var lines []string
		if m.streamBuf != "" {
			lines = append(lines, formatAssistantReply(m.theme, m.streamBuf, false, m.width))
			m.streamBuf = ""
		}
		lines = append(lines, fmt.Sprintf("%s %s", m.theme.Bold(m.theme.Red("Error:")), SanitizeTerminal(ev.Text)))
		return m, tea.Sequence(tea.Println(strings.Join(lines, "\n")), nextEvent)

	case AppEventCancelled:
		var lines []string
		if m.streamBuf != "" {
			lines = append(lines, formatAssistantReply(m.theme, m.streamBuf, false, m.width))
			m.streamBuf = ""
		}
		lines = append(lines, m.theme.Yellow("Cancelled."))
		return m, tea.Sequence(tea.Println(strings.Join(lines, "\n")), nextEvent)

	case AppEventExec:
		m.execActive = true
		execCmd := tea.Exec(&funcExecCommand{fn: ev.ExecFn}, func(err error) tea.Msg {
			if ev.ExecDone != nil {
				ev.ExecDone <- err
			}
			return execFinishedMsg{runID: msg.runID}
		})
		if m.streamBuf != "" {
			formatted := formatAssistantReply(m.theme, m.streamBuf, false, m.width)
			m.streamBuf = ""
			return m, tea.Sequence(tea.Println(formatted), execCmd)
		}
		return m, execCmd

	case AppEventTurnDone:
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
		if m.streamBuf != "" {
			leftover = formatAssistantReply(m.theme, m.streamBuf, false, m.width)
			m.streamBuf = ""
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

	return m, nextEvent
}

func (m AppModel) renderRunningHeader() string {
	var parts []string
	if m.streamBuf != "" {
		rendered := formatAssistantReply(m.theme, m.streamBuf, false, m.width)
		lines := strings.Split(rendered, "\n")
		maxLines := max(4, m.termHeight-10)
		if len(lines) > maxLines {
			lines = append([]string{m.theme.Dim("…")}, lines[len(lines)-maxLines:]...)
		}
		parts = append(parts, strings.Join(lines, "\n"))
	}

	statusText := m.status
	if statusText == "" {
		statusText = "Thinking…"
	}
	var spinLine string
	if m.cancelPending {
		spinLine = fmt.Sprintf("%s %s %s", m.spinner.View(), m.theme.Yellow(statusText), m.theme.Dim(fmt.Sprintf("(%s)", FormatElapsed(m.elapsed))))
	} else {
		spinLine = fmt.Sprintf("%s %s %s", m.spinner.View(), m.theme.Cyan(statusText), m.theme.Dim(fmt.Sprintf("(%s · Esc/Ctrl+C to cancel)", FormatElapsed(m.elapsed))))
	}
	parts = append(parts, TruncateVisible(spinLine, m.width))
	return strings.Join(parts, "\n")
}

func (m AppModel) View() tea.View {
	if m.quitting {
		v := tea.NewView("")
		v.AltScreen = false
		return v
	}

	var b strings.Builder
	headerLines := 0

	if m.state == StateRunning {
		header := m.renderRunningHeader()
		b.WriteString(header)
		b.WriteByte('\n')
		box, _ := m.composer.RenderBox(false, runningStatusHint)
		b.WriteString(box)
		v := tea.NewView(b.String())
		v.AltScreen = false
		return v
	}

	if m.exitHint {
		b.WriteString(TruncateVisible(m.theme.Yellow("Press Ctrl+C again to exit"), m.width))
		b.WriteByte('\n')
		headerLines = 1
	}

	box, cur := m.composer.RenderBox(true, idleStatusHint)
	b.WriteString(box)

	v := tea.NewView(b.String())
	v.AltScreen = false
	if cur != nil {
		cur.Position.Y += headerLines
		v.Cursor = cur
	}
	return v
}

func formatAssistantReply(theme Theme, text string, empty bool, width int) string {
	if empty || strings.TrimSpace(text) == "" {
		return fmt.Sprintf("%s %s", theme.Green("●"), theme.Dim("(empty response)"))
	}
	clean := SanitizeTerminal(strings.ReplaceAll(text, "\r\n", "\n"))
	wrapWidth := max(20, ClampComposerWidth(width)-2)
	wrapped := WrapText(clean, wrapWidth)
	lines := strings.Split(wrapped, "\n")
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s", theme.Green("●"), lines[0])
	for _, line := range lines[1:] {
		b.WriteByte('\n')
		b.WriteString(line)
	}
	return b.String()
}

func RunApp(ctx context.Context, in io.Reader, out io.Writer, theme Theme, initialMeta PromptMeta, onSubmit AppSubmitFunc) error {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, runCancel := context.WithCancel(ctx)
	model := NewAppModel(runCtx, theme, initialMeta, TerminalWidth(out), onSubmit)
	defer func() {
		runCancel()
		close(model.stopCh)
	}()

	p := tea.NewProgram(model, tea.WithContext(runCtx), tea.WithInput(in), tea.WithOutput(out))
	_, err := p.Run()
	return err
}

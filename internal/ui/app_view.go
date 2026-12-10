package ui

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
)

type funcExecCommand struct {
	fn  func(in io.Reader, out io.Writer) error
	in  io.Reader
	out io.Writer
}

func (c *funcExecCommand) Run() error            { return c.fn(c.in, c.out) }
func (c *funcExecCommand) SetStdin(r io.Reader)  { c.in = r }
func (c *funcExecCommand) SetStdout(w io.Writer) { c.out = w }
func (c *funcExecCommand) SetStderr(io.Writer)   {}

func (m AppModel) renderRunningHeader() string {
	var parts []string
	if len(m.streamBuf) > 0 {
		rendered := FormatAssistantLive(m.theme, string(m.streamBuf), m.width)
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

	if m.state == StateApproval {
		v := tea.NewView(m.renderApprovalView())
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

func waitTurnShutdown(wg *sync.WaitGroup, timeout time.Duration) {
	if wg == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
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
		waitTurnShutdown(model.turnWG, shutdownWaitTimeout)
	}()

	p := tea.NewProgram(model, tea.WithContext(runCtx), tea.WithInput(in), tea.WithOutput(out))
	_, err := p.Run()
	return err
}

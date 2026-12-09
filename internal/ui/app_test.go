package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func sendAppMsg(m AppModel, msg tea.Msg) (AppModel, tea.Cmd) {
	next, cmd := m.Update(msg)
	return next.(AppModel), cmd
}

func typeAppText(m AppModel, s string) AppModel {
	for _, r := range s {
		m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return m
}

func TestAppModelIdleToRunningBlockedInputAndTurnDone(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	m := NewAppModel(context.Background(), Theme{Color: false}, PromptMeta{Model: "m1", Workdir: "work", Mode: "ask", Sandbox: "bwrap"}, 80,
		func(_ context.Context, input string, emit func(AppEvent)) (PromptMeta, bool) {
			close(started)
			<-release
			emit(AppEvent{Kind: AppEventTextDelta, Text: "reply to " + input})
			emit(AppEvent{Kind: AppEventTextEnd})
			return PromptMeta{Model: "m1", Workdir: "work", Mode: "ask", Sandbox: "bwrap", Turns: 1, Tokens: 42, ExactTokens: true}, false
		},
	)
	defer close(m.stopCh)

	idleView := m.View()
	if idleView.AltScreen {
		t.Fatal("AppModel must stay in inline mode (AltScreen=false)")
	}
	if idleView.Cursor == nil {
		t.Fatal("idle view must expose hardware cursor")
	}

	m = typeAppText(m, "hello")
	m, cmd := sendAppMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("submit must return startup command")
	}
	if m.State() != StateRunning {
		t.Fatalf("state after submit = %v, want StateRunning", m.State())
	}
	if m.InputValue() != "" {
		t.Fatalf("input after submit = %q, want empty", m.InputValue())
	}

	<-started

	m = typeAppText(m, "stray keys y")
	m, _ = sendAppMsg(m, tea.PasteMsg{Content: "stray paste"})
	m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	if m.InputValue() != "" {
		t.Fatalf("input must stay blocked while running, got %q", m.InputValue())
	}
	if m.Quitting() {
		t.Fatal("Ctrl+D while running must not quit")
	}

	runView := m.View()
	if runView.AltScreen {
		t.Fatal("running view must stay in inline mode")
	}
	if runView.Cursor != nil {
		t.Fatal("running view must hide hardware cursor while box is blurred")
	}
	for _, want := range []string{"Thinking…", "Esc/Ctrl+C", "Working…", "────"} {
		if !strings.Contains(runView.Content, want) {
			t.Fatalf("running view missing %q:\n%s", want, runView.Content)
		}
	}

	m, _ = sendAppMsg(m, appEventMsg{runID: m.runSeq, ev: AppEvent{Kind: AppEventTextDelta, Text: "streaming live"}})
	if !strings.Contains(m.View().Content, "● streaming live") {
		t.Fatalf("running view missing live stream preview:\n%s", m.View().Content)
	}

	m, _ = sendAppMsg(m, appEventMsg{runID: m.runSeq, ev: AppEvent{Kind: AppEventTextEnd}})
	if m.StreamBuffer() != "" {
		t.Fatalf("streamBuf after TextEnd = %q, want empty", m.StreamBuffer())
	}

	close(release)

	m, _ = sendAppMsg(m, appEventMsg{
		runID: m.runSeq,
		ev: AppEvent{
			Kind: AppEventTurnDone,
			Meta: PromptMeta{Model: "m1", Workdir: "work", Mode: "ask", Sandbox: "bwrap", Turns: 1, Tokens: 42, ExactTokens: true},
		},
	})
	if m.State() != StateIdle {
		t.Fatalf("state after TurnDone = %v, want StateIdle", m.State())
	}
	if m.InputValue() != "" {
		t.Fatalf("stray keys leaked into idle composer: %q", m.InputValue())
	}
	afterView := m.View()
	if afterView.Cursor == nil {
		t.Fatal("idle view after TurnDone must restore hardware cursor")
	}
	if !strings.Contains(afterView.Content, "1 turn · 42 tok") {
		t.Fatalf("status bar did not update after TurnDone:\n%s", afterView.Content)
	}
}

func TestAppModelCancelWithEscAndCtrlC(t *testing.T) {
	tests := []struct {
		name string
		key  tea.KeyPressMsg
	}{
		{name: "esc", key: tea.KeyPressMsg{Code: tea.KeyEscape}},
		{name: "ctrl+c", key: tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cancelled := make(chan struct{})
			m := NewAppModel(context.Background(), Theme{Color: false}, PromptMeta{Model: "m1", Workdir: "."}, 80,
				func(ctx context.Context, _ string, _ func(AppEvent)) (PromptMeta, bool) {
					<-ctx.Done()
					close(cancelled)
					return PromptMeta{Model: "m1", Workdir: "."}, false
				},
			)
			defer close(m.stopCh)

			m = typeAppText(m, "long task")
			m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
			if m.State() != StateRunning {
				t.Fatalf("expected StateRunning, got %v", m.State())
			}

			m, _ = sendAppMsg(m, tc.key)
			if !m.CancelPending() {
				t.Fatal("expected CancelPending after cancel key")
			}
			if m.Status() != "Cancelling…" {
				t.Fatalf("status = %q, want Cancelling…", m.Status())
			}

			select {
			case <-cancelled:
			case <-time.After(time.Second):
				t.Fatal("turn context was not cancelled")
			}

			m, _ = sendAppMsg(m, appEventMsg{runID: m.runSeq, ev: AppEvent{Kind: AppEventTurnDone}})
			if m.State() != StateIdle {
				t.Fatalf("state after cancel TurnDone = %v, want StateIdle", m.State())
			}
			if m.CancelPending() {
				t.Fatal("CancelPending must reset on TurnDone")
			}
		})
	}
}

func TestAppModelIdleDoubleCtrlCAndCtrlDExit(t *testing.T) {
	m := NewAppModel(context.Background(), Theme{Color: false}, PromptMeta{Model: "m1", Workdir: "."}, 80, nil)
	defer close(m.stopCh)

	m = typeAppText(m, "draft")
	m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if m.InputValue() != "" {
		t.Fatalf("Ctrl+C on non-empty draft = %q, want empty", m.InputValue())
	}
	if m.ExitHint() || m.Quitting() {
		t.Fatal("clearing draft must not trigger exit hint or quit")
	}

	m, cmd := sendAppMsg(m, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if !m.ExitHint() {
		t.Fatal("first Ctrl+C on empty idle prompt must set exitHint")
	}
	if m.Quitting() || cmd != nil {
		t.Fatal("first Ctrl+C on empty idle prompt must not quit")
	}
	if !strings.Contains(m.View().Content, "Press Ctrl+C again to exit") {
		t.Fatalf("view missing double-Ctrl+C hint:\n%s", m.View().Content)
	}

	m = typeAppText(m, "x")
	if m.ExitHint() {
		t.Fatal("typing must clear exitHint")
	}
	m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if !m.ExitHint() {
		t.Fatal("expected exitHint after empty Ctrl+C")
	}
	m, cmd = sendAppMsg(m, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if !m.Quitting() || cmd == nil {
		t.Fatal("second consecutive Ctrl+C on empty prompt must quit")
	}

	m2 := NewAppModel(context.Background(), Theme{Color: false}, PromptMeta{Model: "m1", Workdir: "."}, 80, nil)
	defer close(m2.stopCh)
	m2 = typeAppText(m2, "keep")
	m2, _ = sendAppMsg(m2, tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	if m2.Quitting() {
		t.Fatal("Ctrl+D on non-empty input must not quit")
	}
	m2, _ = sendAppMsg(m2, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m2, cmd = sendAppMsg(m2, tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	if !m2.Quitting() || cmd == nil {
		t.Fatal("Ctrl+D on empty input must quit immediately")
	}
}

func TestAppModelResizeInIdleAndRunningAndElapsedFormat(t *testing.T) {
	if got := FormatElapsed(400 * time.Millisecond); got != "0.4s" {
		t.Fatalf("FormatElapsed(400ms) = %q, want 0.4s", got)
	}
	if got := FormatElapsed(12500 * time.Millisecond); got != "12.5s" {
		t.Fatalf("FormatElapsed(12.5s) = %q, want 12.5s", got)
	}
	if got := FormatElapsed(65 * time.Second); got != "1m 05s" {
		t.Fatalf("FormatElapsed(65s) = %q, want 1m 05s", got)
	}

	release := make(chan struct{})
	m := NewAppModel(context.Background(), Theme{Color: false}, PromptMeta{Model: "m1", Workdir: "."}, 80,
		func(_ context.Context, _ string, _ func(AppEvent)) (PromptMeta, bool) {
			<-release
			return PromptMeta{Model: "m1", Workdir: "."}, false
		},
	)
	defer close(release)
	defer close(m.stopCh)

	m, _ = sendAppMsg(m, tea.WindowSizeMsg{Width: 50, Height: 30})
	if m.Width() != 50 {
		t.Fatalf("idle resize width = %d, want 50", m.Width())
	}

	m = typeAppText(m, "run")
	m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m, _ = sendAppMsg(m, tea.WindowSizeMsg{Width: 96, Height: 40})
	if m.Width() != 96 {
		t.Fatalf("running resize width = %d, want 96", m.Width())
	}
	if !strings.Contains(m.View().Content, strings.Repeat("─", 96)) {
		t.Fatalf("running view rule did not resize to 96 cols:\n%s", m.View().Content)
	}
}

func TestAppModelStreamBufCapAndShutdownWait(t *testing.T) {
	m := NewAppModel(context.Background(), Theme{Color: false}, PromptMeta{Model: "m1", Workdir: "."}, 80, nil)
	defer close(m.stopCh)

	chunk := strings.Repeat("a", 64*1024)
	for i := 0; i < 20; i++ {
		m.appendStream(chunk)
	}
	if len(m.streamBuf) != maxStreamBufBytes {
		t.Fatalf("streamBuf len = %d, want cap %d", len(m.streamBuf), maxStreamBufBytes)
	}

	m.turnWG.Add(1)
	finished := false
	go func() {
		defer m.turnWG.Done()
		time.Sleep(15 * time.Millisecond)
		finished = true
	}()
	waitTurnShutdown(m.turnWG, time.Second)
	if !finished {
		t.Fatal("waitTurnShutdown returned before turn goroutine completed")
	}
}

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

func startRunningAppForApproval(t *testing.T) (AppModel, chan struct{}, chan struct{}) {
	t.Helper()
	started := make(chan struct{})
	release := make(chan struct{})
	m := NewAppModel(context.Background(), Theme{Color: false}, PromptMeta{Model: "m1", Workdir: "work", Mode: "ask", Sandbox: "bwrap"}, 80,
		func(ctx context.Context, _ string, _ func(AppEvent)) (PromptMeta, bool) {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return PromptMeta{Model: "m1", Workdir: "work", Mode: "ask", Sandbox: "bwrap"}, false
		},
	)
	m = typeAppText(m, "edit file")
	m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	<-started
	return m, started, release
}

func TestAppModelApprovalPreArmFlushAndHiddenComposer(t *testing.T) {
	m, _, release := startRunningAppForApproval(t)
	defer close(release)
	defer close(m.stopCh)

	respCh := make(chan ApprovalDecision, 1)
	m, cmd := sendAppMsg(m, appEventMsg{
		runID: m.runSeq,
		ev: AppEvent{
			Kind: AppEventApproval,
			Approval: &ApprovalPrompt{
				Tool:        "write_file",
				Target:      `"demo.txt"`,
				Proposal:    "Proposal: write_file \"demo.txt\"\n+hello",
				AllowAlways: false,
				Response:    respCh,
			},
		},
	})
	if cmd == nil {
		t.Fatal("AppEventApproval must return print+arm command")
	}
	if m.State() != StateApproval {
		t.Fatalf("state = %v, want StateApproval", m.State())
	}
	if m.ApprovalArmed() {
		t.Fatal("approval must start unarmed to flush buffered input")
	}

	view := m.View()
	if view.AltScreen {
		t.Fatal("approval view must stay inline (AltScreen=false)")
	}
	if view.Cursor != nil {
		t.Fatal("approval view must hide composer cursor")
	}
	if strings.Contains(view.Content, idlePlaceholder) || strings.Contains(view.Content, runningPlaceholder) {
		t.Fatalf("composer must be hidden during approval:\n%s", view.Content)
	}
	for _, want := range []string{"Approval required", `write_file "demo.txt"`, "Allow?", "[y]", "[N/Esc/Enter]", "(flushing input…)"} {
		if !strings.Contains(view.Content, want) {
			t.Fatalf("approval view missing %q:\n%s", want, view.Content)
		}
	}

	preArmMsgs := []tea.Msg{
		tea.KeyPressMsg{Code: 'y', Text: "y"},
		tea.KeyPressMsg{Code: 'a', Text: "a"},
		tea.KeyPressMsg{Code: 'n', Text: "n"},
		tea.KeyPressMsg{Code: tea.KeyEscape},
		tea.KeyPressMsg{Code: tea.KeyEnter},
		tea.KeyPressMsg{Code: 'x', Text: "x"},
		tea.PasteMsg{Content: "y"},
	}
	for _, msg := range preArmMsgs {
		m, _ = sendAppMsg(m, msg)
	}
	if m.State() != StateApproval {
		t.Fatalf("pre-arm stray input resolved approval prematurely: state=%v", m.State())
	}
	select {
	case dec := <-respCh:
		t.Fatalf("pre-arm stray input sent decision %v", dec)
	default:
	}

	m, _ = sendAppMsg(m, approvalArmedMsg{runID: m.runSeq + 1, approvalID: m.approvalSeq})
	m, _ = sendAppMsg(m, approvalArmedMsg{runID: m.runSeq, approvalID: m.approvalSeq + 1})
	if m.ApprovalArmed() {
		t.Fatal("stale approvalArmedMsg must not arm approval")
	}

	m, _ = sendAppMsg(m, approvalArmedMsg{runID: m.runSeq, approvalID: m.approvalSeq})
	if !m.ApprovalArmed() {
		t.Fatal("matching approvalArmedMsg must arm approval")
	}
	if strings.Contains(m.View().Content, "(flushing input…)") {
		t.Fatalf("armed view must clear flushing indicator:\n%s", m.View().Content)
	}

	m, _ = sendAppMsg(m, tea.WindowSizeMsg{Width: 64, Height: 30})
	if m.State() != StateApproval || m.Width() != 64 {
		t.Fatalf("resize during approval = (state=%v width=%d), want (StateApproval, 64)", m.State(), m.Width())
	}

	m, _ = sendAppMsg(m, tea.PasteMsg{Content: "y"})
	if m.State() != StateApproval {
		t.Fatalf("paste of 'y' must not approve or leave StateApproval, got %v", m.State())
	}
	select {
	case dec := <-respCh:
		t.Fatalf("paste of 'y' sent decision %v", dec)
	default:
	}

	m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: 'y', Text: "y"})
	if m.State() != StateRunning {
		t.Fatalf("state after 'y' = %v, want StateRunning", m.State())
	}
	select {
	case dec := <-respCh:
		if dec != ApprovalOnce {
			t.Fatalf("decision = %v, want ApprovalOnce", dec)
		}
	default:
		t.Fatal("expected ApprovalOnce decision on response channel")
	}
	if m.InputValue() != "" {
		t.Fatalf("stray approval keys leaked into composer: %q", m.InputValue())
	}
}

func TestAppModelApprovalKeysStrictDefaultDeny(t *testing.T) {
	cases := []struct {
		name        string
		tool        string
		allowAlways bool
		key         tea.KeyPressMsg
		want        ApprovalDecision
	}{
		{name: "lowercase y allows", tool: "write_file", allowAlways: false, key: tea.KeyPressMsg{Code: 'y', Text: "y"}, want: ApprovalOnce},
		{name: "numlock y allows", tool: "write_file", allowAlways: false, key: tea.KeyPressMsg{Code: 'y', Text: "y", Mod: tea.ModNumLock}, want: ApprovalOnce},
		{name: "capslock y denies", tool: "write_file", allowAlways: false, key: tea.KeyPressMsg{Code: 'y', Text: "y", Mod: tea.ModCapsLock}, want: ApprovalDenied},
		{name: "uppercase Y denies", tool: "write_file", allowAlways: false, key: tea.KeyPressMsg{Code: 'Y', Text: "Y", Mod: tea.ModShift}, want: ApprovalDenied},
		{name: "ctrl+y denies", tool: "write_file", allowAlways: false, key: tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl}, want: ApprovalDenied},
		{name: "alt+y denies", tool: "write_file", allowAlways: false, key: tea.KeyPressMsg{Code: 'y', Mod: tea.ModAlt}, want: ApprovalDenied},
		{name: "repeat y denies", tool: "write_file", allowAlways: false, key: tea.KeyPressMsg{Code: 'y', Text: "y", IsRepeat: true}, want: ApprovalDenied},
		{name: "n denies", tool: "write_file", allowAlways: false, key: tea.KeyPressMsg{Code: 'n', Text: "n"}, want: ApprovalDenied},
		{name: "N denies", tool: "write_file", allowAlways: false, key: tea.KeyPressMsg{Code: 'N', Text: "N", Mod: tea.ModShift}, want: ApprovalDenied},
		{name: "esc denies", tool: "write_file", allowAlways: false, key: tea.KeyPressMsg{Code: tea.KeyEscape}, want: ApprovalDenied},
		{name: "enter denies", tool: "write_file", allowAlways: false, key: tea.KeyPressMsg{Code: tea.KeyEnter}, want: ApprovalDenied},
		{name: "space denies", tool: "write_file", allowAlways: false, key: tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}, want: ApprovalDenied},
		{name: "random x denies", tool: "write_file", allowAlways: false, key: tea.KeyPressMsg{Code: 'x', Text: "x"}, want: ApprovalDenied},
		{name: "ctrl+d denies", tool: "write_file", allowAlways: false, key: tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl}, want: ApprovalDenied},
		{name: "a allows session for non-risky run_command", tool: "run_command", allowAlways: true, key: tea.KeyPressMsg{Code: 'a', Text: "a"}, want: ApprovalAlways},
		{name: "scrolllock a allows session for non-risky run_command", tool: "run_command", allowAlways: true, key: tea.KeyPressMsg{Code: 'a', Text: "a", Mod: tea.ModScrollLock}, want: ApprovalAlways},
		{name: "A denies even when allowAlways", tool: "run_command", allowAlways: true, key: tea.KeyPressMsg{Code: 'A', Text: "A", Mod: tea.ModShift}, want: ApprovalDenied},
		{name: "repeat a denies even when allowAlways", tool: "run_command", allowAlways: true, key: tea.KeyPressMsg{Code: 'a', Text: "a", IsRepeat: true}, want: ApprovalDenied},
		{name: "a denies for risky run_command", tool: "run_command", allowAlways: false, key: tea.KeyPressMsg{Code: 'a', Text: "a"}, want: ApprovalDenied},
		{name: "a denies for write_file even if flag set", tool: "write_file", allowAlways: true, key: tea.KeyPressMsg{Code: 'a', Text: "a"}, want: ApprovalDenied},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, _, release := startRunningAppForApproval(t)
			defer close(release)
			defer close(m.stopCh)

			respCh := make(chan ApprovalDecision, 1)
			m, _ = sendAppMsg(m, appEventMsg{
				runID: m.runSeq,
				ev: AppEvent{
					Kind: AppEventApproval,
					Approval: &ApprovalPrompt{
						Tool:        tc.tool,
						Proposal:    "proposal",
						AllowAlways: tc.allowAlways,
						Response:    respCh,
					},
				},
			})

			if tc.tool == "run_command" && tc.allowAlways {
				if !strings.Contains(m.View().Content, "[a]") {
					t.Fatalf("non-risky run_command view missing [a] option:\n%s", m.View().Content)
				}
			} else if strings.Contains(m.View().Content, "[a]") {
				t.Fatalf("unexpected [a] option for tool=%s allowAlways=%v:\n%s", tc.tool, tc.allowAlways, m.View().Content)
			}

			m, _ = sendAppMsg(m, approvalArmedMsg{runID: m.runSeq, approvalID: m.approvalSeq})
			m, _ = sendAppMsg(m, tc.key)
			if m.State() != StateRunning {
				t.Fatalf("state after key = %v, want StateRunning", m.State())
			}
			select {
			case got := <-respCh:
				if got != tc.want {
					t.Fatalf("decision = %v, want %v", got, tc.want)
				}
			default:
				t.Fatal("missing approval decision on response channel")
			}
		})
	}
}

func TestAppModelApprovalCtrlCAndTurnDoneSafety(t *testing.T) {
	for _, armed := range []bool{false, true} {
		name := "pre-arm"
		if armed {
			name = "armed"
		}
		t.Run("ctrl+c_"+name, func(t *testing.T) {
			m, _, release := startRunningAppForApproval(t)
			defer close(release)
			defer close(m.stopCh)

			respCh := make(chan ApprovalDecision, 1)
			m, _ = sendAppMsg(m, appEventMsg{
				runID: m.runSeq,
				ev: AppEvent{
					Kind: AppEventApproval,
					Approval: &ApprovalPrompt{
						Tool:     "run_command",
						Proposal: "echo hi",
						Response: respCh,
					},
				},
			})
			if armed {
				m, _ = sendAppMsg(m, approvalArmedMsg{runID: m.runSeq, approvalID: m.approvalSeq})
			}

			m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
			if !m.CancelPending() {
				t.Fatal("Ctrl+C during approval must mark CancelPending")
			}
			if m.State() != StateRunning {
				t.Fatalf("state after Ctrl+C = %v, want StateRunning", m.State())
			}
			select {
			case dec := <-respCh:
				if dec != ApprovalDenied {
					t.Fatalf("Ctrl+C decision = %v, want ApprovalDenied", dec)
				}
			default:
				t.Fatal("Ctrl+C must send ApprovalDenied")
			}
		})
	}

	t.Run("cancel_pending_auto_denies_late_approval", func(t *testing.T) {
		m, _, release := startRunningAppForApproval(t)
		defer close(release)
		defer close(m.stopCh)

		m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: tea.KeyEscape})
		if !m.CancelPending() {
			t.Fatal("expected CancelPending after Esc")
		}

		respCh := make(chan ApprovalDecision, 1)
		m, _ = sendAppMsg(m, appEventMsg{
			runID: m.runSeq,
			ev: AppEvent{
				Kind: AppEventApproval,
				Approval: &ApprovalPrompt{
					Tool:     "write_file",
					Proposal: "diff",
					Response: respCh,
				},
			},
		})
		if m.State() != StateRunning {
			t.Fatalf("late approval after cancel entered StateApproval: %v", m.State())
		}
		select {
		case dec := <-respCh:
			if dec != ApprovalDenied {
				t.Fatalf("late approval decision = %v, want ApprovalDenied", dec)
			}
		default:
			t.Fatal("late approval must immediately receive ApprovalDenied")
		}
	})

	t.Run("turn_done_denies_pending_approval", func(t *testing.T) {
		m, _, release := startRunningAppForApproval(t)
		defer close(release)
		defer close(m.stopCh)

		respCh := make(chan ApprovalDecision, 1)
		m, _ = sendAppMsg(m, appEventMsg{
			runID: m.runSeq,
			ev: AppEvent{
				Kind: AppEventApproval,
				Approval: &ApprovalPrompt{
					Tool:     "edit_file",
					Proposal: "diff",
					Response: respCh,
				},
			},
		})

		m, _ = sendAppMsg(m, appEventMsg{runID: m.runSeq, ev: AppEvent{Kind: AppEventTurnDone}})
		if m.State() != StateIdle {
			t.Fatalf("state after TurnDone = %v, want StateIdle", m.State())
		}
		if m.ApprovalArmed() {
			t.Fatal("ApprovalArmed must reset on TurnDone")
		}
		select {
		case dec := <-respCh:
			if dec != ApprovalDenied {
				t.Fatalf("TurnDone pending approval decision = %v, want ApprovalDenied", dec)
			}
		default:
			t.Fatal("TurnDone must deny pending approval")
		}
	})

	t.Run("stale_elapsed_tick_dropped_after_approval_exit", func(t *testing.T) {
		m, _, release := startRunningAppForApproval(t)
		defer close(release)
		defer close(m.stopCh)

		oldTickID := m.tickSeq
		respCh := make(chan ApprovalDecision, 1)
		m, _ = sendAppMsg(m, appEventMsg{
			runID: m.runSeq,
			ev: AppEvent{
				Kind: AppEventApproval,
				Approval: &ApprovalPrompt{
					Tool:     "run_command",
					Proposal: "echo hi",
					Response: respCh,
				},
			},
		})
		m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		if m.tickSeq == oldTickID {
			t.Fatal("approval exit must advance tickSeq")
		}

		var cmd tea.Cmd
		m, cmd = sendAppMsg(m, elapsedTickMsg{runID: m.runSeq, tickID: oldTickID, at: time.Now()})
		if cmd != nil {
			t.Fatal("stale elapsedTickMsg must not schedule duplicate tick")
		}
		_, cmd = sendAppMsg(m, elapsedTickMsg{runID: m.runSeq, tickID: m.tickSeq, at: time.Now()})
		if cmd == nil {
			t.Fatal("current elapsedTickMsg must schedule next tick")
		}
	})
}

func TestAppModelInlineModelPickerNavigationConfirmAndCancel(t *testing.T) {
	models := []string{"model-a", "model-b", "model-c"}

	t.Run("arrow_and_enter_selects_model", func(t *testing.T) {
		m, _, release := startRunningAppForApproval(t)
		defer close(release)
		defer close(m.stopCh)

		respCh := make(chan ModelPickResult, 1)
		m, _ = sendAppMsg(m, appEventMsg{
			runID: m.runSeq,
			ev: AppEvent{
				Kind: AppEventModelPicker,
				ModelPicker: &ModelPickerPrompt{
					Models:   models,
					Current:  "model-b",
					Response: respCh,
				},
			},
		})
		if m.State() != StateModelPicker {
			t.Fatalf("state = %v, want StateModelPicker", m.State())
		}
		v := m.View()
		if v.AltScreen || v.Cursor != nil {
			t.Fatalf("picker view must be inline with nil cursor: alt=%v cur=%v", v.AltScreen, v.Cursor)
		}
		if !strings.Contains(v.Content, "▸ 2. model-b (current)") {
			t.Fatalf("picker did not highlight current model:\n%s", v.Content)
		}

		m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: tea.KeyDown})
		m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
		if m.State() != StateRunning {
			t.Fatalf("state after confirm = %v, want StateRunning", m.State())
		}
		got := <-respCh
		if !got.Changed || got.Chosen != "model-c" {
			t.Fatalf("pick result = %+v, want {model-c true}", got)
		}
	})

	t.Run("digit_jump_and_esc_and_ctrlc_and_turndone", func(t *testing.T) {
		m, _, release := startRunningAppForApproval(t)
		defer close(release)
		defer close(m.stopCh)

		respCh := make(chan ModelPickResult, 1)
		m, _ = sendAppMsg(m, appEventMsg{
			runID: m.runSeq,
			ev: AppEvent{
				Kind: AppEventModelPicker,
				ModelPicker: &ModelPickerPrompt{
					Models:   models,
					Current:  "model-b",
					Response: respCh,
				},
			},
		})
		m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: '1', Text: "1", Mod: tea.ModNumLock})
		got := <-respCh
		if !got.Changed || got.Chosen != "model-a" {
			t.Fatalf("digit 1 jump = %+v, want {model-a true}", got)
		}

		respEsc := make(chan ModelPickResult, 1)
		m, _ = sendAppMsg(m, appEventMsg{
			runID: m.runSeq,
			ev: AppEvent{
				Kind: AppEventModelPicker,
				ModelPicker: &ModelPickerPrompt{
					Models:   models,
					Current:  "model-b",
					Response: respEsc,
				},
			},
		})
		m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: tea.KeyEscape})
		gotEsc := <-respEsc
		if gotEsc.Changed || gotEsc.Chosen != "model-b" {
			t.Fatalf("Esc cancel = %+v, want {model-b false}", gotEsc)
		}

		respCtrlC := make(chan ModelPickResult, 1)
		m, _ = sendAppMsg(m, appEventMsg{
			runID: m.runSeq,
			ev: AppEvent{
				Kind: AppEventModelPicker,
				ModelPicker: &ModelPickerPrompt{
					Models:   models,
					Current:  "model-b",
					Response: respCtrlC,
				},
			},
		})
		m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		if !m.CancelPending() {
			t.Fatal("Ctrl+C in model picker must mark CancelPending")
		}
		gotCC := <-respCtrlC
		if gotCC.Changed {
			t.Fatalf("Ctrl+C pick result must be unchanged, got %+v", gotCC)
		}
	})
}

func TestAppModelNoColorZeroANSIAllStatesAndNumLockSubmit(t *testing.T) {
	m := NewAppModel(context.Background(), Theme{Color: false}, PromptMeta{Model: "m1", Workdir: "work", Mode: "plan", Sandbox: "bwrap", Turns: 2, Tokens: 100, ExactTokens: true}, 80, nil)
	defer close(m.stopCh)

	if strings.Contains(m.View().Content, "\x1b") {
		t.Fatalf("NO_COLOR idle view leaked ANSI: %q", m.View().Content)
	}

	m = typeAppText(m, "hello")
	m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModNumLock})
	if m.State() != StateRunning {
		t.Fatalf("NumLock Enter must submit, got state %v", m.State())
	}
	if strings.Contains(m.View().Content, "\x1b") {
		t.Fatalf("NO_COLOR running view leaked ANSI: %q", m.View().Content)
	}

	respApp := make(chan ApprovalDecision, 1)
	m, _ = sendAppMsg(m, appEventMsg{
		runID: m.runSeq,
		ev: AppEvent{
			Kind: AppEventApproval,
			Approval: &ApprovalPrompt{
				Tool:        "run_command",
				Proposal:    "echo hi",
				AllowAlways: true,
				Response:    respApp,
			},
		},
	})
	if strings.Contains(m.View().Content, "\x1b") {
		t.Fatalf("NO_COLOR approval view leaked ANSI: %q", m.View().Content)
	}

	m, _ = sendAppMsg(m, approvalArmedMsg{runID: m.runSeq, approvalID: m.approvalSeq})
	m, _ = sendAppMsg(m, tea.KeyPressMsg{Code: 'n', Text: "n"})

	respPick := make(chan ModelPickResult, 1)
	m, _ = sendAppMsg(m, appEventMsg{
		runID: m.runSeq,
		ev: AppEvent{
			Kind: AppEventModelPicker,
			ModelPicker: &ModelPickerPrompt{
				Models:   []string{"m1", "m2"},
				Current:  "m1",
				Response: respPick,
			},
		},
	})
	if strings.Contains(m.View().Content, "\x1b") {
		t.Fatalf("NO_COLOR model picker view leaked ANSI: %q", m.View().Content)
	}
}

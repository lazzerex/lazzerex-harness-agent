package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func sendMsg(m ComposerModel, msg tea.Msg) ComposerModel {
	next, _ := m.Update(msg)
	return next.(ComposerModel)
}

func typeText(m ComposerModel, s string) ComposerModel {
	for _, r := range s {
		m = sendMsg(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return m
}

func TestComposerSoftWrapDynamicHeightAndResize(t *testing.T) {
	m := NewComposerModel(Theme{Color: false}, PromptMeta{Model: "m", Workdir: "."}, 44, nil)
	if m.Height() != 1 {
		t.Fatalf("initial height = %d, want 1", m.Height())
	}

	longLine := strings.Repeat("word ", 25)
	m = typeText(m, longLine)
	if m.LineInfo().Height <= 1 {
		t.Fatalf("expected soft-wrapped visual lines > 1, got %+v", m.LineInfo())
	}
	if m.Height() <= 1 || m.Height() > MaxComposerHeight {
		t.Fatalf("expected height in 2..%d after wrapping, got %d", MaxComposerHeight, m.Height())
	}

	narrowH := m.Height()
	m = sendMsg(m, tea.WindowSizeMsg{Width: 100, Height: 30})
	if m.Width() != 100 {
		t.Fatalf("width after resize = %d, want 100", m.Width())
	}
	if m.Height() >= narrowH {
		t.Fatalf("expected fewer wrapped rows at width 100 (%d) than width 44 (%d)", m.Height(), narrowH)
	}
}

func TestComposerBracketedPaste20LinesCapsHeightAndDoesNotSubmit(t *testing.T) {
	m := NewComposerModel(Theme{Color: false}, PromptMeta{Model: "m", Workdir: "."}, 80, nil)

	lines := make([]string, 20)
	for i := range lines {
		lines[i] = fmt.Sprintf("pasted line %02d", i+1)
	}
	pasted := strings.Join(lines, "\r\n")
	m = sendMsg(m, tea.PasteMsg{Content: pasted})

	if _, submitted := m.Submitted(); submitted {
		t.Fatal("bracketed paste must not submit")
	}
	if m.Height() != MaxComposerHeight {
		t.Fatalf("height after 20-line paste = %d, want %d", m.Height(), MaxComposerHeight)
	}
	gotLines := strings.Split(m.Value(), "\n")
	if len(gotLines) != 20 {
		t.Fatalf("pasted line count = %d, want 20", len(gotLines))
	}
	if strings.Contains(m.Value(), "\r") {
		t.Fatal("pasted CRLF must normalize to LF")
	}
}

func TestComposerNewlineKeysAndEnterSubmit(t *testing.T) {
	m := NewComposerModel(Theme{Color: false}, PromptMeta{Model: "m", Workdir: "."}, 80, nil)

	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if _, ok := m.Submitted(); ok {
		t.Fatal("Enter on empty input must not submit")
	}

	m = typeText(m, "line1")
	m = sendMsg(m, tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	m = typeText(m, "line2")
	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt})
	m = typeText(m, "line3")
	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
	m = typeText(m, "line4")

	if _, ok := m.Submitted(); ok {
		t.Fatal("newline keys must not submit")
	}
	if m.Value() != "line1\nline2\nline3\nline4" {
		t.Fatalf("Value() = %q, want 4 lines", m.Value())
	}
	if m.Height() != 4 {
		t.Fatalf("Height() = %d, want 4", m.Height())
	}

	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	got, ok := m.Submitted()
	if !ok || got != "line1\nline2\nline3\nline4" {
		t.Fatalf("Submitted() = (%q, %v), want 4 lines", got, ok)
	}
	if m.View().Content != "" {
		t.Fatalf("expected empty view on quit, got %q", m.View().Content)
	}
}

func TestComposerEditingKeys(t *testing.T) {
	m := NewComposerModel(Theme{Color: false}, PromptMeta{Model: "m", Workdir: "."}, 80, nil)
	m = typeText(m, "one two three")

	m = sendMsg(m, tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl})
	if m.Value() != "one two " {
		t.Fatalf("after Ctrl+W = %q, want %q", m.Value(), "one two ")
	}

	m = sendMsg(m, tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
	m = sendMsg(m, tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl})
	if m.Value() != "one" {
		t.Fatalf("after Ctrl+A + 3*Right + Ctrl+K = %q, want %q", m.Value(), "one")
	}

	m = sendMsg(m, tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl})
	m = typeText(m, " tail")
	m = sendMsg(m, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	if m.Value() != "" {
		t.Fatalf("after Ctrl+U = %q, want empty", m.Value())
	}
}

func TestComposerUnicodeVietnameseAndWideCharsDisplayWidth(t *testing.T) {
	m := NewComposerModel(Theme{Color: false}, PromptMeta{Model: "m", Workdir: "."}, 40, nil)

	vn := "Xin chào thế giới tiếng Việt"
	m = typeText(m, vn)
	if m.Value() != vn {
		t.Fatalf("Vietnamese Value() = %q, want %q", m.Value(), vn)
	}
	info := m.LineInfo()
	if info.CharOffset != len([]rune(vn)) {
		t.Fatalf("Vietnamese CharOffset = %d, want %d", info.CharOffset, len([]rune(vn)))
	}

	m = sendMsg(m, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if m.Value() != "" {
		t.Fatalf("Ctrl+C on non-empty draft should clear, got %q", m.Value())
	}

	wide := "日本語テスト日本語テスト日本語テスト日本語テスト"
	m = typeText(m, wide)
	if m.Value() != wide {
		t.Fatalf("wide Value() = %q, want %q", m.Value(), wide)
	}
	if m.LineInfo().Height < 2 {
		t.Fatalf("expected wide CJK text (display width %d) to wrap at width 40, got %+v", runesDisplayWidth([]rune(wide)), m.LineInfo())
	}
}

func TestComposerHistoryAndCtrlDExit(t *testing.T) {
	history := []string{"first cmd", "second cmd"}
	m := NewComposerModel(Theme{Color: false}, PromptMeta{Model: "m", Workdir: "."}, 80, history)

	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyUp})
	if m.Value() != "second cmd" {
		t.Fatalf("Up #1 = %q, want second cmd", m.Value())
	}
	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyUp})
	if m.Value() != "first cmd" {
		t.Fatalf("Up #2 = %q, want first cmd", m.Value())
	}
	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyDown})
	if m.Value() != "" {
		t.Fatalf("Down back to draft = %q, want empty", m.Value())
	}

	m = typeText(m, "top")
	m = sendMsg(m, tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	m = typeText(m, "bottom")
	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyUp})
	if m.Value() != "top\nbottom" {
		t.Fatalf("Up from line 2 must move cursor up, not load history: got %q", m.Value())
	}

	m2 := NewComposerModel(Theme{Color: false}, PromptMeta{Model: "m", Workdir: "."}, 80, nil)
	m2 = sendMsg(m2, tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	if !m2.Cancelled() {
		t.Fatal("Ctrl+D on empty input must cancel/exit")
	}
}

func TestComposerHistoryDraftPreservationDedupAndWrappedLines(t *testing.T) {
	m := NewComposerModel(Theme{Color: false}, PromptMeta{Model: "m", Workdir: "."}, 44, nil)
	m.AddHistory("alpha")
	m.AddHistory("alpha")
	m.AddHistory("beta")
	if len(m.promptHistory) != 2 {
		t.Fatalf("history len after consecutive dedup = %d, want 2", len(m.promptHistory))
	}

	m = typeText(m, "unsent draft")
	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyUp})
	if m.Value() != "beta" {
		t.Fatalf("Up #1 = %q, want beta", m.Value())
	}
	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyUp})
	if m.Value() != "alpha" {
		t.Fatalf("Up #2 = %q, want alpha", m.Value())
	}
	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyDown})
	if m.Value() != "unsent draft" {
		t.Fatalf("Down back to saved draft = %q, want %q", m.Value(), "unsent draft")
	}

	m = sendMsg(m, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if m.Value() != "" || m.savedDraft != "" {
		t.Fatalf("Ctrl+C did not clear draft and savedDraft: val=%q saved=%q", m.Value(), m.savedDraft)
	}

	wrapped := strings.Repeat("word ", 14)
	m = typeText(m, wrapped)
	if m.LineInfo().RowOffset == 0 {
		t.Fatalf("expected cursor on wrapped row > 0, got %+v", m.LineInfo())
	}
	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyUp})
	if m.Value() != wrapped {
		t.Fatalf("Up on wrapped visual row > 0 must not load history, got %q", m.Value())
	}
}

func TestComposerSlashMenuFilteringSelectionAndNoColor(t *testing.T) {
	m := NewComposerModel(Theme{Color: false}, PromptMeta{Model: "m1", Workdir: "work", Mode: "ask", Sandbox: "bwrap"}, 80, nil)
	m = typeText(m, "/mo")
	view := m.View().Content
	if strings.Contains(view, "\x1b") {
		t.Fatalf("NO_COLOR composer slash menu leaked ANSI escape: %q", view)
	}
	for _, want := range []string{"/mode", "/model"} {
		if !strings.Contains(view, want) {
			t.Fatalf("slash menu missing %q:\n%s", want, view)
		}
	}

	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyTab})
	if m.Value() != "/mode " {
		t.Fatalf("Tab on /mode should append trailing space for args, got %q", m.Value())
	}

	m.ResetInput()
	m = typeText(m, "/he")
	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyTab})
	if m.Value() != "/help" {
		t.Fatalf("Tab on /help should not append trailing space, got %q", m.Value())
	}

	m.ResetInput()
	m = typeText(m, "/mode")
	m = sendMsg(m, tea.KeyPressMsg{Code: tea.KeyDown})
	val, ok := m.ResolveSubmit()
	if !ok || val != "/model" {
		t.Fatalf("ResolveSubmit after /mode + Down = (%q, %v), want (/model, true)", val, ok)
	}

	m.ResetInput()
	m = typeText(m, "/mode")
	val, ok = m.ResolveSubmit()
	if !ok || val != "/mode" {
		t.Fatalf("ResolveSubmit on exact /mode = (%q, %v), want (/mode, true)", val, ok)
	}
}

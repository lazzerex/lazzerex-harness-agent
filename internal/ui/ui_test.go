package ui

import (
	"bufio"
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestFormatUnifiedDiffShowsLineNumbersAndColor(t *testing.T) {
	oldText := "line1\nline2\nline3\n"
	newText := "line1\nchanged\nline3\n"

	plain := FormatUnifiedDiff(oldText, newText, Theme{Color: false})
	if !strings.Contains(plain, "   2 - line2") || !strings.Contains(plain, "   2 + changed") {
		t.Fatalf("unexpected plain numbered diff:\n%s", plain)
	}

	colored := FormatUnifiedDiff(oldText, newText, Theme{Color: true})
	if !strings.Contains(colored, ansiRed) || !strings.Contains(colored, ansiGreen) {
		t.Fatalf("expected ANSI red/green in colored diff:\n%q", colored)
	}
}

func TestRenderMarkdownHandlesHeadingsBulletsInlineAndCodeBlocks(t *testing.T) {
	src := strings.Join([]string{
		"## Summary",
		"- Run `go test` with **care**",
		"```go",
		"fmt.Println(\"**not bold**\")",
		"```",
	}, "\n")

	rendered := RenderMarkdown(src, Theme{Color: true})
	if !strings.Contains(rendered, ansiCyan+"Summary") {
		t.Fatalf("expected cyan heading:\n%q", rendered)
	}
	if !strings.Contains(rendered, "• ") {
		t.Fatalf("expected bullet symbol:\n%s", rendered)
	}
	if !strings.Contains(rendered, ansiCyan+"go test"+ansiReset) {
		t.Fatalf("expected styled inline code:\n%q", rendered)
	}
	if !strings.Contains(rendered, ansiBold+"care"+ansiReset) {
		t.Fatalf("expected styled bold:\n%q", rendered)
	}
	if !strings.Contains(rendered, `fmt.Println("**not bold**")`) {
		t.Fatalf("code block content must remain verbatim:\n%s", rendered)
	}
	if !strings.Contains(rendered, "╭─ ") || !strings.Contains(rendered, "╰─") {
		t.Fatalf("expected framed code block:\n%s", rendered)
	}
}

func TestRenderBoxAlignsWithANSICodes(t *testing.T) {
	theme := Theme{Color: true}
	box := RenderBox("Demo", []string{theme.Cyan("hello"), "world"}, theme.Cyan, theme)
	lines := strings.Split(box, "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 lines, got %d", len(lines))
	}
	firstW := VisibleWidth(lines[0])
	for i, line := range lines {
		if got := VisibleWidth(line); got != firstW {
			t.Fatalf("line %d visible width = %d, want %d\n%s", i, got, firstW, box)
		}
	}
}

func TestSpinnerNoOpWhenColorDisabled(t *testing.T) {
	var out bytes.Buffer
	sp := StartSpinner(&out, Theme{Color: false}, "Thinking...")
	sp.Stop()
	if out.Len() != 0 {
		t.Fatalf("expected no spinner output when color disabled, got %q", out.String())
	}
}

func TestSanitizeTerminalBlocksEscapeInjection(t *testing.T) {
	payload := "rm -rf /\r\x1b[2Kls -la"
	sanitized := SanitizeTerminal(payload)
	if strings.ContainsRune(sanitized, '\x1b') || strings.ContainsRune(sanitized, '\r') {
		t.Fatalf("raw control chars survived sanitization: %q", sanitized)
	}
	if !strings.Contains(sanitized, `\x1b[2K`) || !strings.Contains(sanitized, `\x0d`) {
		t.Fatalf("expected visible hex escapes, got %q", sanitized)
	}

	diff := FormatUnifiedDiff("a\n", "a\n\x1b[31mspoof\r\n", Theme{Color: false})
	if strings.ContainsRune(diff, '\x1b') || strings.ContainsRune(diff, '\r') {
		t.Fatalf("diff leaked raw control chars: %q", diff)
	}

	md := RenderMarkdown("hello \x1b[2Jworld", Theme{Color: false})
	if strings.ContainsRune(md, '\x1b') {
		t.Fatalf("markdown leaked raw ESC: %q", md)
	}
}

func TestRunesDisplayWidthWideChars(t *testing.T) {
	if got := runesDisplayWidth([]rune("abc")); got != 3 {
		t.Fatalf("ASCII width = %d, want 3", got)
	}
	if got := runesDisplayWidth([]rune("日本語")); got != 6 {
		t.Fatalf("CJK width = %d, want 6", got)
	}
}

func TestAskApprovalDefaultsToNoAndReadsLongLines(t *testing.T) {
	plain := Theme{Color: false}
	cases := []struct {
		input string
		want  bool
	}{
		{"\n", false},
		{"", false},
		{"n\n", false},
		{"no\n", false},
		{"y\n", true},
		{"Y\n", true},
		{"yes\n", true},
		{"maybe\n", false},
	}

	for _, tc := range cases {
		var out bytes.Buffer
		reader := bufio.NewReader(strings.NewReader(tc.input))
		got, err := AskApproval(reader, &out, plain, "[proposal] test")
		if err != nil {
			t.Fatalf("input %q: unexpected error: %v", tc.input, err)
		}
		if got != tc.want {
			t.Fatalf("input %q: got %v, want %v", tc.input, got, tc.want)
		}
		if !strings.Contains(out.String(), "Allow? [y/N]: ") {
			t.Fatalf("prompt missing: %q", out.String())
		}
	}

	longLine := strings.Repeat("x", 100*1024)
	reader := bufio.NewReader(strings.NewReader(longLine + "\n"))
	got, ok, err := ReadInputLine(reader)
	if err != nil || !ok || len(got) != len(longLine) {
		t.Fatalf("ReadInputLine long line failed: ok=%v len=%d err=%v", ok, len(got), err)
	}
}

func TestAskCommandApprovalAndPlanBadge(t *testing.T) {
	plain := Theme{Color: false}
	cases := []struct {
		input       string
		allowAlways bool
		want        ApprovalDecision
		wantPrompt  string
	}{
		{"\n", true, ApprovalDenied, "Allow? [y/N/a] (a=session): "},
		{"y\n", true, ApprovalOnce, "Allow? [y/N/a] (a=session): "},
		{"a\n", true, ApprovalAlways, "Allow? [y/N/a] (a=session): "},
		{"always\n", true, ApprovalAlways, "Allow? [y/N/a] (a=session): "},
		{"a\n", false, ApprovalDenied, "Allow? [y/N]: "},
		{"yes\n", false, ApprovalOnce, "Allow? [y/N]: "},
	}

	for _, tc := range cases {
		var out bytes.Buffer
		reader := bufio.NewReader(strings.NewReader(tc.input))
		got, err := AskCommandApproval(reader, &out, plain, "proposal", tc.allowAlways)
		if err != nil {
			t.Fatalf("input %q allowAlways=%v: %v", tc.input, tc.allowAlways, err)
		}
		if got != tc.want {
			t.Fatalf("input %q allowAlways=%v: got %v, want %v", tc.input, tc.allowAlways, got, tc.want)
		}
		if !strings.Contains(out.String(), tc.wantPrompt) {
			t.Fatalf("missing prompt %q in %q", tc.wantPrompt, out.String())
		}
	}

	var planOut, askOut bytes.Buffer
	RenderPrompt(&planOut, plain, "m", "./w", "plan", 1, 10, true)
	if !strings.Contains(planOut.String(), "[plan] ") {
		t.Fatalf("expected [plan] badge in prompt: %q", planOut.String())
	}
	RenderPrompt(&askOut, plain, "m", "./w", "ask", 1, 10, true)
	if strings.Contains(askOut.String(), "[plan]") {
		t.Fatalf("unexpected [plan] badge in ask mode: %q", askOut.String())
	}
}

func TestFormatModelListAndInteractivePickerState(t *testing.T) {
	plain := Theme{Color: false}
	models := []string{"model-alpha", "model-beta", "model-gamma"}

	list := FormatModelList(models, "model-beta", plain)
	if !strings.Contains(list, "▸ 2. model-beta (active)") || !strings.Contains(list, "1. model-alpha") {
		t.Fatalf("unexpected model list:\n%s", list)
	}

	picker := FormatModelPicker(models, 0, "model-beta", plain)
	if !strings.Contains(picker, "▸ 1. model-alpha") || !strings.Contains(picker, "2. model-beta (current)") || !strings.Contains(picker, "↑/↓ move") {
		t.Fatalf("unexpected model picker:\n%s", picker)
	}

	if got := stepModelPickerArrow('A', 0, 3); got != 2 {
		t.Fatalf("arrow up wrap = %d, want 2", got)
	}
	if got := stepModelPickerArrow('B', 2, 3); got != 0 {
		t.Fatalf("arrow down wrap = %d, want 0", got)
	}

	next, act := stepModelPicker('j', 0, 3)
	if next != 1 || act != pickerContinue {
		t.Fatalf("j = (%d, %v), want (1, continue)", next, act)
	}
	next, act = stepModelPicker('k', 0, 3)
	if next != 2 || act != pickerContinue {
		t.Fatalf("k = (%d, %v), want (2, continue)", next, act)
	}
	next, act = stepModelPicker('\r', 1, 3)
	if next != 1 || act != pickerConfirm {
		t.Fatalf("enter = (%d, %v), want (1, confirm)", next, act)
	}
	next, act = stepModelPicker('3', 0, 3)
	if next != 2 || act != pickerConfirm {
		t.Fatalf("digit 3 = (%d, %v), want (2, confirm)", next, act)
	}
	_, act = stepModelPicker('q', 1, 3)
	if act != pickerCancel {
		t.Fatalf("q action = %v, want cancel", act)
	}
	_, act = stepModelPicker(3, 1, 3)
	if act != pickerCancel {
		t.Fatalf("Ctrl+C action = %v, want cancel", act)
	}

	var out bytes.Buffer
	chosen, changed, err := SelectModelInteractive(strings.NewReader(""), &out, plain, models, "model-beta")
	if err != nil || changed || chosen != "model-beta" {
		t.Fatalf("non-TTY SelectModelInteractive = (%q, %v, %v)", chosen, changed, err)
	}
}

func TestMatchSlashCommandsAndGhostSuffix(t *testing.T) {
	all := MatchSlashCommands("/")
	if len(all) != len(SlashCommands) {
		t.Fatalf("got %d matches for '/', want %d", len(all), len(SlashCommands))
	}

	cMatches := MatchSlashCommands("/c")
	if len(cMatches) != 2 {
		t.Fatalf("got %d matches for '/c', want 2 (/compact, /clear)", len(cMatches))
	}

	if got := GhostSuffix("/st", SlashCommand{Name: "/status"}); got != "atus" {
		t.Fatalf("GhostSuffix = %q, want %q", got, "atus")
	}
	if got := GhostSuffix("/status", SlashCommand{Name: "/status"}); got != "" {
		t.Fatalf("GhostSuffix for exact match = %q, want empty", got)
	}
	if got := MatchSlashCommands("/model gemini"); len(got) != 0 {
		t.Fatalf("expected no matches once args start, got %v", got)
	}
	if got := MatchSlashCommands("hello"); len(got) != 0 {
		t.Fatalf("expected no matches for non-slash input, got %v", got)
	}
}

func TestSuggestClosestCommand(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"/stat", "/status"},
		{"/compct", "/compact"},
		{"/hlep", "/help"},
		{"/ext", "/exit"},
		{"/totallyunknown", ""},
	}
	for _, tc := range cases {
		if got := SuggestClosestCommand(tc.input); got != tc.want {
			t.Fatalf("SuggestClosestCommand(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func BenchmarkFormatUnifiedDiff200Lines(b *testing.B) {
	var oldB, newB strings.Builder
	for i := 1; i <= 200; i++ {
		fmt.Fprintf(&oldB, "func step%d(value int) int { return value + %d }\n", i, i)
		if i == 40 || i == 120 || i == 180 {
			fmt.Fprintf(&newB, "func step%d(value int) int { return value * %d }\n", i, i)
		} else {
			fmt.Fprintf(&newB, "func step%d(value int) int { return value + %d }\n", i, i)
		}
	}
	oldText := oldB.String()
	newText := newB.String()
	theme := Theme{Color: true}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = FormatUnifiedDiff(oldText, newText, theme)
	}
}

func BenchmarkRenderMarkdown(b *testing.B) {
	reply := strings.Join([]string{
		"## Summary",
		"",
		"Updated `main.go` and **verified** all checks:",
		"- Added `os.OpenRoot` confinement in `sandbox.go`",
		"- Added `edit_file` with **unified diff** preview",
		"",
		"```go",
		"func main() {",
		"    fmt.Println(\"hello\")",
		"}",
		"```",
	}, "\n")
	theme := Theme{Color: true}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = RenderMarkdown(reply, theme)
	}
}

func BenchmarkMatchSlashCommands(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		matches := MatchSlashCommands("/co")
		if len(matches) > 0 {
			_ = GhostSuffix("/co", matches[0])
		}
	}
}

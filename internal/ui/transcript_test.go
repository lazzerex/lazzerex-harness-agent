package ui

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRenderMarkdownElementsNoColorAndColor(t *testing.T) {
	md := "# Title\n\nSome **bold** text with `inline()`.\n\n- first item\n- second item\n"

	plain := RenderMarkdown(md, Theme{Color: false}, 80)
	if strings.Contains(plain, "\x1b") {
		t.Fatalf("NO_COLOR markdown leaked ANSI escape codes: %q", plain)
	}
	for _, want := range []string{"Title", "bold", "`inline()`", "first item", "second item"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("plain markdown missing %q:\n%s", want, plain)
		}
	}

	colored := RenderMarkdown(md, Theme{Color: true}, 80)
	if !strings.Contains(colored, "\x1b[") {
		t.Fatalf("color markdown should include ANSI styles:\n%q", colored)
	}
	if strings.Contains(colored, "\x1b[48;") {
		t.Fatalf("color markdown must not emit hardcoded 256/RGB background colors:\n%q", colored)
	}
	stripped := StripANSI(colored)
	for _, want := range []string{"# Title", "bold", "`inline()`", "• first item", "• second item"} {
		if !strings.Contains(stripped, want) {
			t.Fatalf("colored markdown stripped output missing %q:\n%s", want, stripped)
		}
	}
}

func TestRenderMarkdownCodeBlockCopyPastePreservation(t *testing.T) {
	codeLines := []string{
		`package main`,
		`import "fmt"`,
		`func main() {`,
		`	fmt.Println("keep_this_long_identifier_intact_without_wrapping_or_gutters")`,
		`}`,
	}
	md := "Here is the code:\n\n```go\n" + strings.Join(codeLines, "\n") + "\n```\n"

	for _, color := range []bool{false, true} {
		out := FormatAssistantTurn(Theme{Color: color}, md, false, 60)
		stripped := StripANSI(out)
		lines := strings.Split(stripped, "\n")

		for _, line := range lines {
			if strings.HasSuffix(line, " ") {
				t.Fatalf("color=%v: line has trailing space padding: %q", color, line)
			}
		}

		for _, wantLine := range codeLines {
			found := false
			for _, gotLine := range lines {
				if gotLine == wantLine {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("color=%v: exact code line %q not preserved verbatim in:\n%q", color, wantLine, stripped)
			}
		}
	}

	codeFirst := "```go\nfmt.Println(\"start\")\n```\n"
	outFirst := StripANSI(FormatAssistantTurn(Theme{Color: false}, codeFirst, false, 80))
	if !strings.HasPrefix(outFirst, "●\nfmt.Println(\"start\")") {
		t.Fatalf("code-first assistant turn should keep code line 0 at col 0, got %q", outFirst)
	}
}

func TestRenderMarkdownStripsOSC8Hyperlinks(t *testing.T) {
	md := "Check [secret](file:///etc/passwd) and [docs](https://example.com)."
	for _, color := range []bool{false, true} {
		out := RenderMarkdown(md, Theme{Color: color}, 80)
		if strings.Contains(out, "\x1b]") {
			t.Fatalf("color=%v: OSC 8 hyperlink escape leaked: %q", color, out)
		}
		if !color && strings.Contains(out, "\x1b") {
			t.Fatalf("NO_COLOR link output leaked ANSI escape: %q", out)
		}
		plain := StripANSI(out)
		for _, want := range []string{"secret", "file:///etc/passwd", "docs", "https://example.com"} {
			if !strings.Contains(plain, want) {
				t.Fatalf("color=%v: stripped link output missing %q: %q", color, want, plain)
			}
		}
	}

	if got := StripOSC("a\x1b]8;;https://evil.test\x07b\x1b]8;;\x1b\\c"); got != "abc" {
		t.Fatalf("StripOSC = %q, want abc", got)
	}
}

func TestRenderMarkdownSanitizesInjectedANSIAndWrapsUnicode(t *testing.T) {
	malicious := "Safe \x1b[31minjected\x1b[0m text"
	out := RenderMarkdown(malicious, Theme{Color: false}, 80)
	if strings.Contains(out, "\x1b[31m") {
		t.Fatalf("raw ANSI escape leaked through RenderMarkdown: %q", out)
	}
	if !strings.Contains(out, `\x1b[31m`) {
		t.Fatalf("expected sanitized escape sequence in output: %q", out)
	}

	vn := "Xin chào thế giới tiếng Việt với câu văn dài để kiểm tra tự động xuống dòng chuẩn xác."
	wrapped := RenderMarkdown(vn, Theme{Color: false}, 40)
	for _, line := range strings.Split(wrapped, "\n") {
		if VisibleWidth(line) > 40 {
			t.Fatalf("wrapped line exceeds width 40 (%d): %q", VisibleWidth(line), line)
		}
	}
}

func TestFormatUserTurnAndAssistantEmptyFallback(t *testing.T) {
	user := FormatUserTurn(Theme{Color: false}, "inspect superlongunbrokenidentifiernamethatexceedsfortycolumns", 40)
	if !strings.Contains(user, "❯ inspect") || !strings.Contains(user, "-") {
		t.Fatalf("FormatUserTurn did not wrap with prefix/hyphen: %q", user)
	}

	empty := FormatAssistantTurn(Theme{Color: false}, "", true, 80)
	if empty != "● (empty response)" {
		t.Fatalf("empty assistant turn = %q, want %q", empty, "● (empty response)")
	}
}

func TestFormatToolBlockAndErrorStyling(t *testing.T) {
	plain := Theme{Color: false}
	color := Theme{Color: true}

	autoLine := FormatToolBlock(plain, ToolBlock{
		Tool:    "read_file",
		Target:  `"internal/ui/app.go"`,
		Status:  ToolAuto,
		Summary: "142 lines",
		Elapsed: 2 * time.Millisecond,
	})
	if autoLine != `  ● read_file "internal/ui/app.go" · 142 lines (2ms)` {
		t.Fatalf("auto tool block = %q", autoLine)
	}

	approvedLine := FormatToolBlock(plain, ToolBlock{
		Tool:    "write_file",
		Target:  `"demo.txt"`,
		Status:  ToolApproved,
		Summary: "Wrote 5 bytes",
		Elapsed: 1 * time.Millisecond,
	})
	if approvedLine != `  ✔ write_file "demo.txt" · Wrote 5 bytes (1ms)` {
		t.Fatalf("approved tool block = %q", approvedLine)
	}

	deniedLine := FormatToolBlock(plain, ToolBlock{
		Tool:   "edit_file",
		Target: `"demo.txt"`,
		Status: ToolDenied,
	})
	if deniedLine != `  ○ edit_file "demo.txt" · denied` {
		t.Fatalf("denied tool block = %q", deniedLine)
	}

	blockedLine := FormatToolBlock(plain, ToolBlock{
		Tool:    "write_file",
		Status:  ToolBlocked,
		Summary: "blocked (plan mode)",
	})
	if blockedLine != `  ✖ write_file · blocked (plan mode)` {
		t.Fatalf("blocked tool block = %q", blockedLine)
	}

	errPlain := FormatToolBlock(plain, ToolBlock{
		Tool:    "read_file",
		Target:  `"missing.txt"`,
		Status:  ToolError,
		Elapsed: 3 * time.Millisecond,
		ErrText: "open missing.txt: no such file",
	})
	if errPlain != `  ✖ read_file "missing.txt" · error: open missing.txt: no such file (3ms)` {
		t.Fatalf("error tool block = %q", errPlain)
	}

	errColored := FormatToolBlock(color, ToolBlock{
		Tool:    "read_file",
		Target:  `"missing.txt"`,
		Status:  ToolError,
		Elapsed: 3 * time.Millisecond,
		ErrText: "not found",
	})
	if !strings.Contains(errColored, ansiRed+"✖"+ansiReset) || !strings.Contains(errColored, ansiRed+"· error: not found"+ansiReset) {
		t.Fatalf("error tool block missing red ANSI styling: %q", errColored)
	}
}

func TestAppModelHandlesToolAndNoticeEvents(t *testing.T) {
	m := NewAppModel(context.Background(), Theme{Color: false}, PromptMeta{Model: "m1", Workdir: "."}, 80, nil)
	defer close(m.stopCh)
	m.state = StateRunning
	m.runSeq = 1
	m.eventCh = make(chan AppEvent, 4)

	m, cmd := sendAppMsg(m, appEventMsg{
		runID: 1,
		ev: AppEvent{
			Kind: AppEventToolResult,
			Tool: &ToolBlock{
				Tool:    "read_file",
				Target:  `"a.go"`,
				Status:  ToolAuto,
				Summary: "10 lines",
				Elapsed: time.Millisecond,
			},
		},
	})
	if cmd == nil {
		t.Fatal("AppEventToolResult must return print+wait command")
	}

	m, cmd = sendAppMsg(m, appEventMsg{
		runID: 1,
		ev: AppEvent{
			Kind:   AppEventNotice,
			Notice: NoticeWarn,
			Text:   "Model rotated: a -> b",
		},
	})
	if cmd == nil {
		t.Fatal("AppEventNotice must return print+wait command")
	}
}

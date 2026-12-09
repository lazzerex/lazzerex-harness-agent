package ui

import (
	"strings"

	"charm.land/glamour/v2"
	"charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
)

func boolPtr(b bool) *bool    { return &b }
func strPtr(s string) *string { return &s }
func uintPtr(u uint) *uint    { return &u }

func markdownStyleConfig(color bool) ansi.StyleConfig {
	if !color {
		cfg := styles.NoTTYStyleConfig
		cfg.Document.Margin = uintPtr(0)
		cfg.Document.BlockPrefix = ""
		cfg.Document.BlockSuffix = ""
		cfg.Code.Prefix = "`"
		cfg.Code.Suffix = "`"
		cfg.CodeBlock.Margin = uintPtr(0)
		cfg.CodeBlock.Indent = uintPtr(0)
		cfg.CodeBlock.Chroma = &ansi.Chroma{}
		return cfg
	}

	return ansi.StyleConfig{
		Document: ansi.StyleBlock{
			Margin: uintPtr(0),
		},
		BlockQuote: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Faint: boolPtr(true),
			},
			Indent:      uintPtr(1),
			IndentToken: strPtr("│ "),
		},
		List: ansi.StyleList{
			LevelIndent: 2,
		},
		Heading: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				BlockSuffix: "\n",
				Color:       strPtr("6"),
				Bold:        boolPtr(true),
			},
		},
		H1: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "# ",
				Color:  strPtr("6"),
				Bold:   boolPtr(true),
			},
		},
		H2: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "## ",
				Color:  strPtr("6"),
				Bold:   boolPtr(true),
			},
		},
		H3: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "### ",
				Color:  strPtr("6"),
				Bold:   boolPtr(true),
			},
		},
		H4: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "#### ",
				Color:  strPtr("6"),
				Bold:   boolPtr(true),
			},
		},
		H5: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "##### ",
				Color:  strPtr("6"),
			},
		},
		H6: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "###### ",
				Color:  strPtr("6"),
				Faint:  boolPtr(true),
			},
		},
		Strikethrough: ansi.StylePrimitive{
			CrossedOut: boolPtr(true),
		},
		Emph: ansi.StylePrimitive{
			Italic: boolPtr(true),
		},
		Strong: ansi.StylePrimitive{
			Bold: boolPtr(true),
		},
		HorizontalRule: ansi.StylePrimitive{
			Color:  strPtr("8"),
			Format: "\n────────\n",
		},
		Item: ansi.StylePrimitive{
			BlockPrefix: "• ",
		},
		Enumeration: ansi.StylePrimitive{
			BlockPrefix: ". ",
		},
		Task: ansi.StyleTask{
			Ticked:   "[x] ",
			Unticked: "[ ] ",
		},
		Link: ansi.StylePrimitive{
			Color:     strPtr("4"),
			Underline: boolPtr(true),
		},
		LinkText: ansi.StylePrimitive{
			Color: strPtr("6"),
			Bold:  boolPtr(true),
		},
		Image: ansi.StylePrimitive{
			Color:     strPtr("4"),
			Underline: boolPtr(true),
		},
		ImageText: ansi.StylePrimitive{
			Format: "Image: {{.text}}",
		},
		Code: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Color:  strPtr("3"),
				Prefix: "`",
				Suffix: "`",
			},
		},
		CodeBlock: ansi.StyleCodeBlock{
			StyleBlock: ansi.StyleBlock{
				Margin: uintPtr(0),
				Indent: uintPtr(0),
			},
			Chroma: &ansi.Chroma{
				Comment:             ansi.StylePrimitive{Color: strPtr("ansibrightblack")},
				CommentPreproc:      ansi.StylePrimitive{Color: strPtr("ansimagenta")},
				Keyword:             ansi.StylePrimitive{Color: strPtr("ansiblue"), Bold: boolPtr(true)},
				KeywordReserved:     ansi.StylePrimitive{Color: strPtr("ansiblue"), Bold: boolPtr(true)},
				KeywordNamespace:    ansi.StylePrimitive{Color: strPtr("ansiblue"), Bold: boolPtr(true)},
				KeywordType:         ansi.StylePrimitive{Color: strPtr("ansicyan")},
				Operator:            ansi.StylePrimitive{Color: strPtr("ansiyellow")},
				NameBuiltin:         ansi.StylePrimitive{Color: strPtr("ansimagenta")},
				NameTag:             ansi.StylePrimitive{Color: strPtr("ansiblue")},
				NameAttribute:       ansi.StylePrimitive{Color: strPtr("ansicyan")},
				NameClass:           ansi.StylePrimitive{Color: strPtr("ansicyan"), Bold: boolPtr(true)},
				NameConstant:        ansi.StylePrimitive{Color: strPtr("ansimagenta")},
				NameDecorator:       ansi.StylePrimitive{Color: strPtr("ansiyellow")},
				NameException:       ansi.StylePrimitive{Color: strPtr("ansired")},
				NameFunction:        ansi.StylePrimitive{Color: strPtr("ansicyan")},
				LiteralNumber:       ansi.StylePrimitive{Color: strPtr("ansimagenta")},
				LiteralString:       ansi.StylePrimitive{Color: strPtr("ansigreen")},
				LiteralStringEscape: ansi.StylePrimitive{Color: strPtr("ansiyellow")},
				Error:               ansi.StylePrimitive{Color: strPtr("ansired")},
				GenericDeleted:      ansi.StylePrimitive{Color: strPtr("ansired")},
				GenericInserted:     ansi.StylePrimitive{Color: strPtr("ansigreen")},
				GenericEmph:         ansi.StylePrimitive{Italic: boolPtr(true)},
				GenericStrong:       ansi.StylePrimitive{Bold: boolPtr(true)},
				GenericSubheading:   ansi.StylePrimitive{Color: strPtr("ansicyan"), Bold: boolPtr(true)},
			},
		},
		Table: ansi.StyleTable{
			CenterSeparator: strPtr("┼"),
			ColumnSeparator: strPtr("│"),
			RowSeparator:    strPtr("─"),
		},
		DefinitionDescription: ansi.StylePrimitive{
			BlockPrefix: "\n• ",
		},
	}
}

type mdSegment struct {
	isCode bool
	text   string
}

func splitMarkdownSegments(md string) []mdSegment {
	lines := strings.Split(md, "\n")
	var (
		segs      []mdSegment
		buf       []string
		inCode    bool
		fenceChar byte
		fenceLen  int
	)
	flush := func(isCode bool) {
		if len(buf) == 0 {
			return
		}
		segs = append(segs, mdSegment{isCode: isCode, text: strings.Join(buf, "\n")})
		buf = nil
	}
	for _, line := range lines {
		if !inCode {
			if ch, n, ok := parseFenceOpen(line); ok {
				flush(false)
				inCode = true
				fenceChar = ch
				fenceLen = n
				buf = append(buf, line)
				continue
			}
			buf = append(buf, line)
			continue
		}
		buf = append(buf, line)
		if isFenceClose(line, fenceChar, fenceLen) {
			flush(true)
			inCode = false
			fenceChar = 0
			fenceLen = 0
		}
	}
	flush(inCode)
	return segs
}

func parseFenceOpen(line string) (byte, int, bool) {
	trimmed := trimUpToThreeSpaces(line)
	if len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') {
		return 0, 0, false
	}
	ch := trimmed[0]
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.ContainsRune(trimmed[n:], '`') {
		return 0, 0, false
	}
	return ch, n, true
}

func isFenceClose(line string, ch byte, minLen int) bool {
	trimmed := trimUpToThreeSpaces(line)
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < minLen {
		return false
	}
	return strings.Trim(trimmed[n:], " \t") == ""
}

func trimUpToThreeSpaces(s string) string {
	i := 0
	for i < 3 && i < len(s) && s[i] == ' ' {
		i++
	}
	return s[i:]
}

func renderGlamourSegment(text string, theme Theme, wrapWidth int) string {
	opts := []glamour.TermRendererOption{
		glamour.WithStyles(markdownStyleConfig(theme.Color)),
		glamour.WithWordWrap(wrapWidth),
		glamour.WithPreservedNewLines(),
	}
	if theme.Color {
		opts = append(opts, glamour.WithChromaFormatter("terminal16"))
	} else {
		opts = append(opts, glamour.WithChromaFormatter("noop"))
	}
	r, err := glamour.NewTermRenderer(opts...)
	if err != nil {
		if wrapWidth > 0 {
			return WrapText(strings.TrimSpace(text), wrapWidth)
		}
		return strings.TrimSpace(text)
	}
	defer r.Close()

	rendered, err := r.Render(text)
	if err != nil {
		if wrapWidth > 0 {
			return WrapText(strings.TrimSpace(text), wrapWidth)
		}
		return strings.TrimSpace(text)
	}
	return trimRenderedLines(StripOSC(rendered))
}

func RenderMarkdown(md string, theme Theme, width int) string {
	clean := SanitizeTerminal(strings.ReplaceAll(strings.ReplaceAll(md, "\r\n", "\n"), "\r", "\n"))
	if strings.TrimSpace(clean) == "" {
		return ""
	}
	wrapWidth := max(20, ClampComposerWidth(width))
	segs := splitMarkdownSegments(clean)
	rendered := make([]string, 0, len(segs))
	for _, seg := range segs {
		if strings.TrimSpace(seg.text) == "" {
			continue
		}
		w := wrapWidth
		if seg.isCode {
			w = 0
		}
		part := renderGlamourSegment(seg.text, theme, w)
		if part != "" {
			rendered = append(rendered, part)
		}
	}
	return strings.Join(rendered, "\n\n")
}

func trimRenderedLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = trimTrailingVisibleSpaces(line)
	}
	start := 0
	for start < len(lines) && strings.TrimSpace(StripANSI(lines[start])) == "" {
		start++
	}
	end := len(lines)
	for end > start && strings.TrimSpace(StripANSI(lines[end-1])) == "" {
		end--
	}
	if start >= end {
		return ""
	}
	return strings.Join(lines[start:end], "\n")
}

func trimTrailingVisibleSpaces(line string) string {
	var suffix strings.Builder
	for {
		trimmed := strings.TrimRight(line, " \t")
		if len(trimmed) != len(line) {
			line = trimmed
			continue
		}
		if strings.HasSuffix(line, ansiReset) {
			suffix.WriteString(ansiReset)
			line = strings.TrimSuffix(line, ansiReset)
			continue
		}
		break
	}
	if suffix.Len() > 0 && line != "" {
		return line + suffix.String()
	}
	return line
}

package ui

import "strings"

func RenderMarkdown(text string, theme Theme) string {
	safeText := SanitizeTerminal(strings.ReplaceAll(text, "\r\n", "\n"))
	lines := strings.Split(strings.TrimSuffix(safeText, "\n"), "\n")
	var out []string
	inCode := false
	codeLang := ""
	var codeLines []string

	flushCode := func() {
		title := "code"
		if codeLang != "" {
			title = codeLang
		}
		out = append(out, RenderOpenFrame(title, strings.Join(codeLines, "\n"), theme.Dim, theme))
		codeLines = nil
		codeLang = ""
	}

	for _, rawLine := range lines {
		line := strings.TrimSuffix(rawLine, "\r")
		trimmed := strings.TrimSpace(line)

		if strings.HasPrefix(trimmed, "```") {
			if inCode {
				flushCode()
				inCode = false
			} else {
				inCode = true
				codeLang = strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
			}
			continue
		}

		if inCode {
			codeLines = append(codeLines, line)
			continue
		}

		out = append(out, renderMarkdownLine(line, theme))
	}

	if inCode {
		flushCode()
	}

	return strings.Join(out, "\n")
}

func renderMarkdownLine(line string, theme Theme) string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return ""
	}
	if trimmed == "---" || trimmed == "***" {
		return theme.Dim(strings.Repeat("─", 44))
	}

	if heading, level, ok := parseHeading(trimmed); ok {
		rendered := renderInlineMarkdown(heading, theme)
		if level <= 2 {
			return theme.Bold(theme.Cyan(rendered))
		}
		return theme.Bold(rendered)
	}

	indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	rest := line[len(indent):]
	if strings.HasPrefix(rest, "- ") || strings.HasPrefix(rest, "* ") {
		return indent + theme.Cyan("• ") + renderInlineMarkdown(rest[2:], theme)
	}

	return renderInlineMarkdown(line, theme)
}

func parseHeading(trimmed string) (string, int, bool) {
	level := 0
	for level < len(trimmed) && level < 6 && trimmed[level] == '#' {
		level++
	}
	if level == 0 || level >= len(trimmed) || trimmed[level] != ' ' {
		return "", 0, false
	}
	return strings.TrimSpace(trimmed[level+1:]), level, true
}

func renderInlineMarkdown(line string, theme Theme) string {
	var b strings.Builder
	for i := 0; i < len(line); {
		if line[i] == '`' {
			end := strings.IndexByte(line[i+1:], '`')
			if end > 0 {
				code := line[i+1 : i+1+end]
				if theme.Color {
					b.WriteString(theme.Cyan(code))
				} else {
					b.WriteByte('`')
					b.WriteString(code)
					b.WriteByte('`')
				}
				i += end + 2
				continue
			}
		}

		if i+1 < len(line) && line[i] == '*' && line[i+1] == '*' {
			end := strings.Index(line[i+2:], "**")
			if end > 0 {
				boldText := line[i+2 : i+2+end]
				b.WriteString(theme.Bold(boldText))
				i += end + 4
				continue
			}
		}

		b.WriteByte(line[i])
		i++
	}
	return b.String()
}

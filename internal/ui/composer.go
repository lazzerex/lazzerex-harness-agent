package ui

import (
	"fmt"
	"io"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

const (
	MinComposerHeight       = 1
	MaxComposerHeight       = 8
	MaxComposerContentLines = 1000
)

func ClampComposerWidth(w int) int {
	if w <= 0 {
		return defComposerWidth
	}
	if w < minComposerWidth {
		return minComposerWidth
	}
	if w > maxComposerWidth {
		return maxComposerWidth
	}
	return w
}

type ComposerModel struct {
	ta            textarea.Model
	theme         Theme
	meta          PromptMeta
	width         int
	promptHistory []string
	histIdx       int
	savedDraft    string
	selectedIdx   int
	submitted     string
	hasSubmitted  bool
	cancelled     bool
	quitting      bool
}

func NewComposerModel(theme Theme, meta PromptMeta, width int, promptHistory []string) ComposerModel {
	w := ClampComposerWidth(width)
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.CharLimit = 0
	ta.MaxWidth = 0
	ta.DynamicHeight = true
	ta.MinHeight = MinComposerHeight
	ta.MaxHeight = MaxComposerHeight
	ta.MaxContentHeight = MaxComposerContentLines
	ta.EndOfBufferCharacter = ' '
	ta.Placeholder = "Message…"
	ta.SetVirtualCursor(false)

	km := textarea.DefaultKeyMap()
	km.InsertNewline = key.NewBinding(
		key.WithKeys("ctrl+j", "alt+enter", "shift+enter"),
		key.WithHelp("ctrl+j", "insert newline"),
	)
	ta.KeyMap = km

	ta.SetPromptFunc(2, func(info textarea.PromptInfo) string {
		if info.LineNumber == 0 {
			return "❯ "
		}
		return "  "
	})

	styles := textarea.DefaultStyles(true)
	styles.Focused.Base = lipgloss.NewStyle()
	styles.Focused.Text = lipgloss.NewStyle()
	styles.Focused.CursorLine = lipgloss.NewStyle()
	styles.Focused.EndOfBuffer = lipgloss.NewStyle()
	styles.Focused.Placeholder = lipgloss.NewStyle()
	styles.Focused.Prompt = lipgloss.NewStyle()
	if theme.Color {
		styles.Focused.Placeholder = lipgloss.NewStyle().Faint(true)
		styles.Focused.Prompt = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	}
	styles.Blurred = styles.Focused
	if theme.Color {
		styles.Blurred.Prompt = lipgloss.NewStyle().Faint(true)
		styles.Blurred.Text = lipgloss.NewStyle().Faint(true)
	}
	ta.SetStyles(styles)
	ta.SetWidth(w)
	ta.Focus()

	return ComposerModel{
		ta:            ta,
		theme:         theme,
		meta:          meta,
		width:         w,
		promptHistory: promptHistory,
		histIdx:       len(promptHistory),
	}
}

func (m ComposerModel) Init() tea.Cmd {
	return nil
}

func (m ComposerModel) Value() string {
	return m.ta.Value()
}

func (m ComposerModel) Height() int {
	return m.ta.Height()
}

func (m ComposerModel) Width() int {
	return m.width
}

func (m ComposerModel) Submitted() (string, bool) {
	return m.submitted, m.hasSubmitted
}

func (m ComposerModel) Cancelled() bool {
	return m.cancelled
}

func (m ComposerModel) LineInfo() textarea.LineInfo {
	return m.ta.LineInfo()
}

func (m *ComposerModel) Focus() {
	m.ta.Focus()
}

func (m *ComposerModel) Blur() {
	m.ta.Blur()
}

func (m *ComposerModel) SetPlaceholder(placeholder string) {
	m.ta.Placeholder = placeholder
}

func (m *ComposerModel) SetMeta(meta PromptMeta) {
	m.meta = meta
}

func (m *ComposerModel) SetWidth(w int) {
	m.width = ClampComposerWidth(w)
	m.ta.SetWidth(m.width)
}

func (m *ComposerModel) ResetInput() {
	m.ta.Reset()
	m.selectedIdx = 0
	m.histIdx = len(m.promptHistory)
	m.savedDraft = ""
}

func (m *ComposerModel) AddHistory(entry string) {
	if strings.TrimSpace(entry) == "" {
		return
	}
	m.promptHistory = append(m.promptHistory, entry)
	m.histIdx = len(m.promptHistory)
	m.savedDraft = ""
}

func (m *ComposerModel) ResolveSubmit() (string, bool) {
	val := m.ta.Value()
	if strings.TrimSpace(val) == "" {
		return "", false
	}
	if !strings.Contains(val, "\n") && strings.HasPrefix(val, "/") && !isExactSlashCommand(val) && !strings.Contains(val, " ") {
		if m.acceptSlashSelection(false) {
			val = m.ta.Value()
		}
	}
	return val, true
}

func (m ComposerModel) slashMatches() []SlashCommand {
	val := m.ta.Value()
	if strings.Contains(val, "\n") {
		return nil
	}
	return MatchSlashCommands(val)
}

func (m ComposerModel) atFirstVisualLine() bool {
	return m.ta.Line() == 0 && m.ta.LineInfo().RowOffset == 0
}

func (m ComposerModel) atLastVisualLine() bool {
	info := m.ta.LineInfo()
	return m.ta.Line() >= m.ta.LineCount()-1 && info.RowOffset >= max(0, info.Height-1)
}

func (m *ComposerModel) acceptSlashSelection(addSpaceForArgs bool) bool {
	matches := m.slashMatches()
	if len(matches) == 0 {
		return false
	}
	if m.selectedIdx >= len(matches) {
		m.selectedIdx = 0
	}
	chosen := matches[m.selectedIdx]
	replacement := chosen.Name
	if addSpaceForArgs && chosen.Args != "" {
		replacement += " "
	}
	m.ta.SetValue(replacement)
	m.ta.CursorEnd()
	m.selectedIdx = 0
	return true
}

func (m ComposerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = ClampComposerWidth(msg.Width)
		m.ta.SetWidth(m.width)
		return m, nil

	case tea.PasteMsg:
		msg.Content = strings.ReplaceAll(strings.ReplaceAll(msg.Content, "\r\n", "\n"), "\r", "\n")
		m.selectedIdx = 0
		var cmd tea.Cmd
		m.ta, cmd = m.ta.Update(msg)
		return m, cmd

	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c":
			if m.ta.Value() != "" {
				m.ta.Reset()
				m.selectedIdx = 0
				m.histIdx = len(m.promptHistory)
				return m, nil
			}
			m.cancelled = true
			m.quitting = true
			return m, tea.Quit

		case "ctrl+d":
			if m.ta.Value() == "" {
				m.cancelled = true
				m.quitting = true
				return m, tea.Quit
			}

		case "enter", "ctrl+m":
			if msg.Key().Mod == 0 {
				val := m.ta.Value()
				if strings.TrimSpace(val) == "" {
					return m, nil
				}
				if !strings.Contains(val, "\n") && strings.HasPrefix(val, "/") && !isExactSlashCommand(val) && !strings.Contains(val, " ") {
					if m.acceptSlashSelection(false) {
						val = m.ta.Value()
					}
				}
				m.submitted = val
				m.hasSubmitted = true
				m.quitting = true
				return m, tea.Quit
			}

		case "tab":
			if m.acceptSlashSelection(true) {
				return m, nil
			}

		case "up":
			if matches := m.slashMatches(); len(matches) > 0 {
				m.selectedIdx = (m.selectedIdx - 1 + len(matches)) % len(matches)
				return m, nil
			}
			if m.atFirstVisualLine() && m.histIdx > 0 {
				if m.histIdx == len(m.promptHistory) {
					m.savedDraft = m.ta.Value()
				}
				m.histIdx--
				m.ta.SetValue(m.promptHistory[m.histIdx])
				m.ta.MoveToEnd()
				return m, nil
			}

		case "down":
			if matches := m.slashMatches(); len(matches) > 0 {
				m.selectedIdx = (m.selectedIdx + 1) % len(matches)
				return m, nil
			}
			if m.atLastVisualLine() && m.histIdx < len(m.promptHistory) {
				m.histIdx++
				if m.histIdx == len(m.promptHistory) {
					m.ta.SetValue(m.savedDraft)
				} else {
					m.ta.SetValue(m.promptHistory[m.histIdx])
				}
				m.ta.MoveToEnd()
				return m, nil
			}
		}
	}

	var cmd tea.Cmd
	m.ta, cmd = m.ta.Update(msg)
	if matches := m.slashMatches(); len(matches) == 0 {
		m.selectedIdx = 0
	} else if m.selectedIdx >= len(matches) {
		m.selectedIdx = len(matches) - 1
	}
	return m, cmd
}

func (m ComposerModel) RenderBox(showSlashMenu bool, statusHint string) (string, *tea.Cursor) {
	rule := m.theme.Dim(strings.Repeat("─", m.width))
	var b strings.Builder
	b.WriteString(rule)
	b.WriteByte('\n')
	b.WriteString(m.ta.View())
	b.WriteByte('\n')
	b.WriteString(rule)

	if showSlashMenu {
		if matches := m.slashMatches(); len(matches) > 0 {
			b.WriteString(m.renderSlashMenu(matches))
		} else {
			b.WriteByte('\n')
			b.WriteString(FormatStatusBarWithHint(m.theme, m.meta, m.width, statusHint))
		}
	} else {
		b.WriteByte('\n')
		b.WriteString(FormatStatusBarWithHint(m.theme, m.meta, m.width, statusHint))
	}

	var cur *tea.Cursor
	if m.ta.Focused() {
		if c := m.ta.Cursor(); c != nil {
			c.Position.Y++
			cur = c
		}
	}
	return b.String(), cur
}

func (m ComposerModel) View() tea.View {
	if m.quitting {
		return tea.NewView("")
	}
	content, cur := m.RenderBox(true, "Enter send · Ctrl+J newline · /help")
	v := tea.NewView(content)
	v.Cursor = cur
	return v
}

func (m ComposerModel) renderSlashMenu(matches []SlashCommand) string {
	visible := matches
	start := 0
	if len(visible) > maxVisibleSuggestions {
		if m.selectedIdx >= maxVisibleSuggestions {
			start = m.selectedIdx - maxVisibleSuggestions + 1
		}
		visible = matches[start : start+maxVisibleSuggestions]
	}

	var b strings.Builder
	for i, cmd := range visible {
		actualIdx := start + i
		label := fmt.Sprintf("%-16s", cmd.Name+cmd.Args)
		var row string
		if actualIdx == m.selectedIdx {
			row = fmt.Sprintf("%s %s %s", m.theme.Cyan("▸"), m.theme.Bold(m.theme.Cyan(label)), cmd.Desc)
		} else {
			row = fmt.Sprintf("  %s %s", m.theme.Dim(label), m.theme.Dim(cmd.Desc))
		}
		b.WriteByte('\n')
		b.WriteString(TruncateVisible(row, m.width))
	}
	if len(matches) > maxVisibleSuggestions {
		hint := fmt.Sprintf("  %s", m.theme.Dim(fmt.Sprintf("... (%d matches, Tab to complete, ↑/↓ to select)", len(matches))))
		b.WriteByte('\n')
		b.WriteString(TruncateVisible(hint, m.width))
	}
	return b.String()
}

func FormatSubmittedPrompt(theme Theme, text string, width int) string {
	clean := strings.TrimSpace(SanitizeTerminal(strings.ReplaceAll(text, "\r\n", "\n")))
	if clean == "" {
		return ""
	}
	wrapWidth := max(20, ClampComposerWidth(width)-2)
	wrapped := WrapText(clean, wrapWidth)
	lines := strings.Split(wrapped, "\n")
	var b strings.Builder
	fmt.Fprintf(&b, "\n%s %s", theme.Bold(theme.Cyan("❯")), theme.Bold(lines[0]))
	for _, line := range lines[1:] {
		fmt.Fprintf(&b, "\n  %s", theme.Bold(line))
	}
	return b.String()
}

func printSubmittedPrompt(out io.Writer, theme Theme, text string) {
	formatted := FormatSubmittedPrompt(theme, text, TerminalWidth(out))
	if formatted == "" {
		return
	}
	fmt.Fprintln(out, formatted)
}

func readComposerLine(in io.Reader, out io.Writer, theme Theme, meta PromptMeta, promptHistory []string) (string, bool, error) {
	model := NewComposerModel(theme, meta, TerminalWidth(out), promptHistory)
	p := tea.NewProgram(model, tea.WithInput(in), tea.WithOutput(out))
	finalModel, err := p.Run()
	if err != nil {
		return "", false, err
	}
	final, ok := finalModel.(ComposerModel)
	if !ok {
		return "", false, nil
	}
	if final.cancelled || !final.hasSubmitted {
		return "", false, nil
	}
	printSubmittedPrompt(out, theme, final.submitted)
	return final.submitted, true, nil
}

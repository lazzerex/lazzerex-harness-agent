package ui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

const pickerStatusHint = "Esc cancel"

type ModelPickResult struct {
	Chosen  string
	Changed bool
}

type ModelPickerPrompt struct {
	Models   []string
	Current  string
	Selected int
	Response chan<- ModelPickResult
}

func sendModelPickResult(p *ModelPickerPrompt, res ModelPickResult) {
	if p == nil || p.Response == nil {
		return
	}
	select {
	case p.Response <- res:
	default:
	}
}

func (m *AppModel) resolveModelPicker(res ModelPickResult) {
	if m.pendingPicker == nil {
		return
	}
	sendModelPickResult(m.pendingPicker, res)
	m.pendingPicker = nil
	m.state = StateRunning
	if !m.cancelPending {
		m.status = "Working…"
	}
}

func (m AppModel) handleModelPickerEvent(req *ModelPickerPrompt, nextEvent tea.Cmd) (tea.Model, tea.Cmd) {
	if req == nil {
		return m, nextEvent
	}
	if m.cancelPending || len(req.Models) == 0 {
		sendModelPickResult(req, ModelPickResult{Chosen: req.Current, Changed: false})
		return m, nextEvent
	}
	if m.pendingPicker != nil {
		sendModelPickResult(m.pendingPicker, ModelPickResult{Chosen: m.pendingPicker.Current, Changed: false})
	}
	prompt := ModelPickerPrompt{
		Models:   slices.Clone(req.Models),
		Current:  req.Current,
		Response: req.Response,
	}
	for i, model := range prompt.Models {
		if model == prompt.Current {
			prompt.Selected = i
			break
		}
	}
	m.pendingPicker = &prompt
	m.state = StateModelPicker
	m.composer.Blur()

	if partial := m.takeStream(); partial != "" {
		return m, tea.Sequence(tea.Println(FormatAssistantTurn(m.theme, partial, false, m.width)), nextEvent)
	}
	return m, nextEvent
}

func (m AppModel) handleModelPickerKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.pendingPicker == nil || len(m.pendingPicker.Models) == 0 {
		m.state = StateRunning
		return m, tea.Batch(m.spinner.Tick, m.nextElapsedTickCmd())
	}
	p := m.pendingPicker
	count := len(p.Models)
	key := msg.Key()

	switch msg.String() {
	case "ctrl+c":
		m.cancelActiveTurn()
		m.resolveModelPicker(ModelPickResult{Chosen: p.Current, Changed: false})
		return m, tea.Batch(m.spinner.Tick, m.nextElapsedTickCmd())
	case "esc", "q", "Q":
		m.resolveModelPicker(ModelPickResult{Chosen: p.Current, Changed: false})
		return m, tea.Batch(m.spinner.Tick, m.nextElapsedTickCmd())
	case "up", "k", "K":
		p.Selected = (p.Selected - 1 + count) % count
		return m, nil
	case "down", "j", "J":
		p.Selected = (p.Selected + 1) % count
		return m, nil
	case "enter", "ctrl+m":
		if key.Mod&^lockKeyModMask == 0 {
			chosen := p.Models[p.Selected]
			m.resolveModelPicker(ModelPickResult{Chosen: chosen, Changed: chosen != p.Current})
			return m, tea.Batch(m.spinner.Tick, m.nextElapsedTickCmd())
		}
	default:
		s := msg.String()
		if len(s) == 1 && s[0] >= '1' && s[0] <= '9' && key.Mod&^lockKeyModMask == 0 {
			idx := int(s[0] - '1')
			if idx < count {
				chosen := p.Models[idx]
				m.resolveModelPicker(ModelPickResult{Chosen: chosen, Changed: chosen != p.Current})
				return m, tea.Batch(m.spinner.Tick, m.nextElapsedTickCmd())
			}
		}
	}
	return m, nil
}

func (m AppModel) renderModelPickerView() string {
	var body string
	if m.pendingPicker != nil && len(m.pendingPicker.Models) > 0 {
		raw := FormatModelPicker(m.pendingPicker.Models, m.pendingPicker.Selected, m.pendingPicker.Current, m.theme)
		lines := strings.Split(raw, "\n")
		for i, line := range lines {
			lines[i] = TruncateVisible(line, m.width)
		}
		body = strings.Join(lines, "\n")
	}
	rule := m.theme.Dim(strings.Repeat("─", m.width))
	statusBar := FormatStatusBarWithHint(m.theme, m.meta, m.width, pickerStatusHint)

	var b strings.Builder
	if body != "" {
		b.WriteString(body)
		b.WriteByte('\n')
	}
	b.WriteString(rule)
	b.WriteByte('\n')
	b.WriteString(statusBar)
	return b.String()
}

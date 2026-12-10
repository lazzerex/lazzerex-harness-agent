package ui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

const (
	approvalArmDelay         = 150 * time.Millisecond
	approvalStatusHint       = "y allow · N/Esc/Enter deny"
	approvalAlwaysStatusHint = "y allow · a session · N/Esc/Enter deny"
	approvalLockModMask      = tea.ModNumLock | tea.ModScrollLock
)

type ApprovalPrompt struct {
	Tool        string
	Target      string
	Proposal    string
	AllowAlways bool
	Response    chan<- ApprovalDecision
}

type approvalArmedMsg struct {
	runID      int
	approvalID int
}

func approvalArmCmd(runID, approvalID int) tea.Cmd {
	return tea.Tick(approvalArmDelay, func(time.Time) tea.Msg {
		return approvalArmedMsg{runID: runID, approvalID: approvalID}
	})
}

func sendApprovalDecision(p *ApprovalPrompt, dec ApprovalDecision) {
	if p == nil || p.Response == nil {
		return
	}
	select {
	case p.Response <- dec:
	default:
	}
}

func (m *AppModel) resolveApproval(dec ApprovalDecision) {
	if m.pendingApproval == nil {
		return
	}
	sendApprovalDecision(m.pendingApproval, dec)
	m.pendingApproval = nil
	m.approvalArmed = false
	m.state = StateRunning
	if !m.cancelPending {
		m.status = "Working…"
	}
}

func (m AppModel) handleApprovalEvent(req *ApprovalPrompt, nextEvent tea.Cmd) (tea.Model, tea.Cmd) {
	if req == nil {
		return m, nextEvent
	}
	if m.cancelPending {
		sendApprovalDecision(req, ApprovalDenied)
		return m, nextEvent
	}
	if m.pendingApproval != nil {
		sendApprovalDecision(m.pendingApproval, ApprovalDenied)
	}
	prompt := *req
	if prompt.Tool != "run_command" {
		prompt.AllowAlways = false
	}
	m.pendingApproval = &prompt
	m.approvalArmed = false
	m.approvalSeq++
	m.state = StateApproval
	m.composer.Blur()

	var printParts []string
	if partial := m.takeStream(); partial != "" {
		printParts = append(printParts, FormatAssistantTurn(m.theme, partial, false, m.width))
	}
	if proposal := strings.TrimRight(StripOSC(prompt.Proposal), "\n"); proposal != "" {
		printParts = append(printParts, proposal)
	}
	armCmd := approvalArmCmd(m.runSeq, m.approvalSeq)
	if len(printParts) > 0 {
		return m, tea.Batch(tea.Sequence(tea.Println(strings.Join(printParts, "\n")), armCmd), nextEvent)
	}
	return m, tea.Batch(armCmd, nextEvent)
}

func (m AppModel) handleApprovalKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+c" {
		m.cancelActiveTurn()
		m.resolveApproval(ApprovalDenied)
		return m, tea.Batch(m.spinner.Tick, m.nextElapsedTickCmd())
	}
	if !m.approvalArmed {
		return m, nil
	}
	dec := ApprovalDenied
	key := msg.Key()
	if key.Mod&^approvalLockModMask == 0 && !key.IsRepeat {
		switch msg.String() {
		case "y":
			dec = ApprovalOnce
		case "a":
			if m.pendingApproval != nil && m.pendingApproval.AllowAlways {
				dec = ApprovalAlways
			}
		}
	}
	m.resolveApproval(dec)
	return m, tea.Batch(m.spinner.Tick, m.nextElapsedTickCmd())
}

func (m AppModel) renderApprovalView() string {
	rule := m.theme.Dim(strings.Repeat("─", m.width))
	toolLabel := "tool"
	allowAlways := false
	if m.pendingApproval != nil {
		if name := SanitizeInline(m.pendingApproval.Tool); name != "" {
			toolLabel = name
		}
		if target := SanitizeInline(m.pendingApproval.Target); target != "" {
			toolLabel += " " + target
		}
		allowAlways = m.pendingApproval.AllowAlways
	}

	header := fmt.Sprintf("%s %s", m.theme.Bold(m.theme.Yellow("Approval required")), m.theme.Dim("· "+toolLabel))
	var promptLine string
	var hint string
	if allowAlways {
		promptLine = fmt.Sprintf("%s %s %s %s %s %s",
			m.theme.Bold(m.theme.Yellow("Allow?")),
			m.theme.Bold("[y]"), "allow once ·",
			m.theme.Bold("[a]"), "allow session ·",
			m.theme.Dim("[N/Esc/Enter] deny"),
		)
		hint = approvalAlwaysStatusHint
	} else {
		promptLine = fmt.Sprintf("%s %s %s %s",
			m.theme.Bold(m.theme.Yellow("Allow?")),
			m.theme.Bold("[y]"), "allow ·",
			m.theme.Dim("[N/Esc/Enter] deny"),
		)
		hint = approvalStatusHint
	}
	if !m.approvalArmed {
		promptLine += " " + m.theme.Dim("(flushing input…)")
	}
	statusBar := FormatStatusBarWithHint(m.theme, m.meta, m.width, hint)

	var b strings.Builder
	b.WriteString(rule)
	b.WriteByte('\n')
	b.WriteString(TruncateVisible(header, m.width))
	b.WriteByte('\n')
	b.WriteString(TruncateVisible(promptLine, m.width))
	b.WriteByte('\n')
	b.WriteString(rule)
	b.WriteByte('\n')
	b.WriteString(statusBar)
	return b.String()
}

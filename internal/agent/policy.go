package agent

import (
	"fmt"
	"strings"

	"github.com/lazzerex/lazzerex-harness-agent/internal/tools"
)

type Mode string

const (
	ModeAsk  Mode = "ask"
	ModePlan Mode = "plan"
)

func ParseMode(raw string) (Mode, error) {
	switch Mode(strings.ToLower(strings.TrimSpace(raw))) {
	case ModeAsk:
		return ModeAsk, nil
	case ModePlan:
		return ModePlan, nil
	default:
		return "", fmt.Errorf("invalid mode %q (expected ask or plan)", raw)
	}
}

type Policy struct {
	Mode            Mode
	allowedCommands map[string]bool
}

func (p *Policy) ActiveMode() Mode {
	if p != nil && p.Mode == ModePlan {
		return ModePlan
	}
	return ModeAsk
}

func (p *Policy) SetMode(mode Mode) {
	p.Mode = mode
}

func (p *Policy) IsReadOnly() bool {
	return p.ActiveMode() == ModePlan
}

func (p *Policy) IsToolAllowed(name string) bool {
	if p.IsReadOnly() && tools.IsMutatingTool(name) {
		return false
	}
	return true
}

func (p *Policy) IsCommandAllowed(command string) bool {
	if p == nil || len(p.allowedCommands) == 0 {
		return false
	}
	key := strings.TrimSpace(command)
	if key == "" {
		return false
	}
	return p.allowedCommands[key]
}

func (p *Policy) AllowCommand(command string) {
	key := strings.TrimSpace(command)
	if key == "" {
		return
	}
	if p.allowedCommands == nil {
		p.allowedCommands = make(map[string]bool)
	}
	p.allowedCommands[key] = true
}

func (p *Policy) AllowedCommandCount() int {
	if p == nil {
		return 0
	}
	return len(p.allowedCommands)
}

package agent

import (
	"fmt"
	"io"
	"strings"

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
)

type streamPrinter struct {
	out      io.Writer
	theme    ui.Theme
	secret   string
	onFirst  func()
	buf      string
	started  bool
	lastByte byte
}

func (p *streamPrinter) Write(delta string) {
	if delta == "" {
		return
	}
	p.buf += delta
	if p.secret != "" {
		p.buf = llm.RedactText(p.buf, p.secret)
	}
	hold := pendingSecretPrefixLen(p.buf, p.secret)
	if hold == 0 && strings.HasSuffix(p.buf, "\r") {
		hold = 1
	}
	readyLen := len(p.buf) - hold
	if readyLen <= 0 {
		return
	}
	ready := p.buf[:readyLen]
	p.buf = p.buf[readyLen:]
	p.emit(ready)
}

func (p *streamPrinter) Flush() {
	if p.buf == "" {
		return
	}
	rem := p.buf
	p.buf = ""
	if p.secret != "" {
		rem = llm.RedactText(rem, p.secret)
	}
	p.emit(rem)
}

func (p *streamPrinter) emit(text string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !p.started {
		text = strings.TrimLeft(text, " \t\r\n")
		if text == "" {
			return
		}
		if p.onFirst != nil {
			p.onFirst()
		}
		fmt.Fprintf(p.out, "%s ", p.theme.Bold(p.theme.Green("Agent:")))
		p.started = true
	}
	safe := ui.SanitizeTerminal(text)
	if safe == "" {
		return
	}
	fmt.Fprint(p.out, safe)
	p.lastByte = safe[len(safe)-1]
}

func (p *streamPrinter) FinishLine() {
	if p.started && p.lastByte != '\n' {
		fmt.Fprintln(p.out)
		p.lastByte = '\n'
	}
}

func pendingSecretPrefixLen(s, secret string) int {
	if secret == "" || s == "" {
		return 0
	}
	maxLen := len(secret) - 1
	if maxLen > len(s) {
		maxLen = len(s)
	}
	for n := maxLen; n > 0; n-- {
		if strings.HasPrefix(secret, s[len(s)-n:]) {
			return n
		}
	}
	return 0
}

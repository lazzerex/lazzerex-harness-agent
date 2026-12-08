package agent

import (
	"fmt"
	"io"
	"strings"

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
)

type streamPrinter struct {
	out          io.Writer
	theme        ui.Theme
	secret       string
	maxWidth     int
	onFirst      func()
	buf          string
	wordBuf      string
	pendingSpace bool
	col          int
	started      bool
	lastByte     byte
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
	if p.buf != "" {
		rem := p.buf
		p.buf = ""
		if p.secret != "" {
			rem = llm.RedactText(rem, p.secret)
		}
		p.emit(rem)
	}
	p.flushWord()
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
		fmt.Fprintf(p.out, "%s ", p.theme.Green("●"))
		p.started = true
		p.col = 2
	}
	safe := ui.SanitizeTerminal(text)
	if safe == "" {
		return
	}
	if p.maxWidth <= 0 {
		p.writeRaw(safe)
		return
	}
	for _, r := range safe {
		switch r {
		case '\n':
			p.flushWord()
			p.pendingSpace = false
			p.writeRaw("\n")
			p.col = 0
		case ' ', '\t':
			p.flushWord()
			if p.col > 0 {
				p.pendingSpace = true
			}
		default:
			p.wordBuf += string(r)
			if p.col == 0 && ui.VisibleWidth(p.wordBuf) > p.maxWidth {
				lines := strings.Split(ui.WrapText(p.wordBuf, p.maxWidth), "\n")
				for _, line := range lines[:len(lines)-1] {
					p.writeRaw(line + "\n")
				}
				p.wordBuf = lines[len(lines)-1]
			}
		}
	}
}

func (p *streamPrinter) flushWord() {
	if p.wordBuf == "" {
		return
	}
	word := p.wordBuf
	p.wordBuf = ""
	ww := ui.VisibleWidth(word)
	spaceW := 0
	if p.pendingSpace && p.col > 0 {
		spaceW = 1
	}
	if p.maxWidth <= 0 || p.col+spaceW+ww <= p.maxWidth {
		if spaceW == 1 {
			p.writeRaw(" ")
		}
		p.pendingSpace = false
		p.writeRaw(word)
		p.col += spaceW + ww
		return
	}
	p.pendingSpace = false
	if p.col > 0 {
		p.writeRaw("\n")
		p.col = 0
	}
	if ww <= p.maxWidth {
		p.writeRaw(word)
		p.col = ww
		return
	}
	wrapped := ui.WrapText(word, p.maxWidth)
	lines := strings.Split(wrapped, "\n")
	for i, line := range lines {
		if i > 0 {
			p.writeRaw("\n")
		}
		p.writeRaw(line)
		p.col = ui.VisibleWidth(line)
	}
}

func (p *streamPrinter) writeRaw(s string) {
	if s == "" {
		return
	}
	fmt.Fprint(p.out, s)
	p.lastByte = s[len(s)-1]
}

func (p *streamPrinter) FinishLine() {
	if p.started && p.lastByte != '\n' {
		fmt.Fprintln(p.out)
		p.lastByte = '\n'
		p.col = 0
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

type streamRedactor struct {
	secret  string
	onFirst func()
	onChunk func(string)
	buf     string
	started bool
}

func (r *streamRedactor) Write(delta string) {
	if delta == "" {
		return
	}
	r.buf += delta
	if r.secret != "" {
		r.buf = llm.RedactText(r.buf, r.secret)
	}
	hold := pendingSecretPrefixLen(r.buf, r.secret)
	if hold == 0 && strings.HasSuffix(r.buf, "\r") {
		hold = 1
	}
	readyLen := len(r.buf) - hold
	if readyLen <= 0 {
		return
	}
	ready := r.buf[:readyLen]
	r.buf = r.buf[readyLen:]
	r.emit(ready)
}

func (r *streamRedactor) Flush() {
	if r.buf == "" {
		return
	}
	rem := r.buf
	r.buf = ""
	if r.secret != "" {
		rem = llm.RedactText(rem, r.secret)
	}
	r.emit(rem)
}

func (r *streamRedactor) emit(text string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !r.started {
		text = strings.TrimLeft(text, " \t\r\n")
		if text == "" {
			return
		}
		if r.onFirst != nil {
			r.onFirst()
		}
		r.started = true
	}
	if r.onChunk != nil {
		r.onChunk(text)
	}
}

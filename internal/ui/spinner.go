package ui

import (
	"fmt"
	"io"
	"time"
)

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

type Spinner struct {
	out   io.Writer
	theme Theme
	label string
	stopC chan struct{}
	doneC chan struct{}
}

func StartSpinner(out io.Writer, theme Theme, label string) *Spinner {
	s := &Spinner{out: out, theme: theme, label: label}
	if !theme.Color || out == nil {
		return s
	}
	s.stopC = make(chan struct{})
	s.doneC = make(chan struct{})
	start := time.Now()

	go func() {
		defer close(s.doneC)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		idx := 0
		for {
			elapsed := FormatDurationShort(time.Since(start))
			frame := s.theme.Cyan(spinnerFrames[idx%len(spinnerFrames)])
			fmt.Fprintf(s.out, "\r\033[K%s %s %s", frame, s.theme.Dim(s.label), s.theme.Dim(elapsed))
			idx++
			select {
			case <-s.stopC:
				fmt.Fprint(s.out, "\r\033[K")
				return
			case <-ticker.C:
			}
		}
	}()
	return s
}

func (s *Spinner) Stop() {
	if s == nil || s.stopC == nil {
		return
	}
	close(s.stopC)
	<-s.doneC
	s.stopC = nil
}

package tui

import (
	"strings"
	"sync"
)

// LineSink is an io.Writer whose target is attached later: it exists before
// the TUI app does (so main can hand it to code started earlier) and forwards
// each written line once Run attaches a target. Lines written before that are
// dropped.
type LineSink struct {
	mu sync.Mutex
	fn func(line string)
}

// Set attaches the function that displays a line (nil detaches).
func (s *LineSink) Set(fn func(line string)) {
	s.mu.Lock()
	s.fn = fn
	s.mu.Unlock()
}

// Write forwards each non-empty line of p to the attached target.
func (s *LineSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	fn := s.fn
	s.mu.Unlock()
	if fn != nil {
		for _, l := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
			if l != "" {
				fn(l)
			}
		}
	}
	return len(p), nil
}

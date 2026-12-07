package pluginrunner

import (
	"bytes"
	"regexp"
	"strings"
	"sync"
)

var bearerPattern = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._~+/=-]+`)

type logRing struct {
	mu      sync.Mutex
	lines   []string
	secrets []string
}

func (l *logRing) add(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.secrets {
		if s != "" {
			line = strings.ReplaceAll(line, s, "[REDACTED]")
		}
	}
	line = bearerPattern.ReplaceAllString(line, "Bearer [REDACTED]")
	r := []rune(line)
	if len(r) > 512 {
		line = string(r[:512])
	}
	l.lines = append(l.lines, line)
	if len(l.lines) > 100 {
		l.lines = append([]string(nil), l.lines[len(l.lines)-100:]...)
	}
}
func (l *logRing) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string{}, l.lines...)
}

// Each stream has its own parser so PEM blocks remain hidden across writes.
type logStream struct {
	ring    *logRing
	pending []byte
	private bool
}

func (w *logStream) Write(b []byte) (int, error) {
	n := len(b)
	for _, c := range b {
		if c == '\n' {
			w.line()
			w.pending = nil
			continue
		}
		if len(w.pending) < 4096 {
			w.pending = append(w.pending, c)
		}
	}
	return n, nil
}
func (w *logStream) line() {
	s := string(bytes.TrimSuffix(w.pending, []byte{'\r'}))
	if strings.Contains(s, "BEGIN ") && strings.Contains(s, "PRIVATE KEY") {
		w.private = true
		w.ring.add("[PRIVATE KEY REDACTED]")
	}
	if w.private {
		if strings.Contains(s, "END ") && strings.Contains(s, "PRIVATE KEY") {
			w.private = false
		}
		return
	}
	w.ring.add(s)
}
func (w *logStream) flush() {
	if len(w.pending) > 0 {
		w.line()
		w.pending = nil
	}
}

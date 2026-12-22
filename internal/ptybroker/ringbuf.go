package ptybroker

import (
	"regexp"
	"strings"
	"sync"
)

const DefaultRingCapacity = 2 * 1024 * 1024 // 2MB raw byte buffer

// RingBuffer is a concurrency-safe circular byte buffer for zero-parse PTY replay.
type RingBuffer struct {
	mu   sync.RWMutex
	buf  []byte
	cap  int
	pos  int
	full bool
}

func NewRingBuffer(capacity int) *RingBuffer {
	if capacity <= 0 {
		capacity = DefaultRingCapacity
	}
	return &RingBuffer{
		buf: make([]byte, capacity),
		cap: capacity,
	}
}

func (r *RingBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if len(p) >= r.cap {
		copy(r.buf, p[len(p)-r.cap:])
		r.pos = 0
		r.full = true
		return len(p), nil
	}

	first := r.cap - r.pos
	if len(p) <= first {
		copy(r.buf[r.pos:], p)
		r.pos += len(p)
		if r.pos == r.cap {
			r.pos = 0
			r.full = true
		}
		return len(p), nil
	}

	copy(r.buf[r.pos:], p[:first])
	rem := len(p) - first
	copy(r.buf[0:], p[first:])
	r.pos = rem
	r.full = true
	return len(p), nil
}

func (r *RingBuffer) Bytes() []byte {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if !r.full {
		out := make([]byte, r.pos)
		copy(out, r.buf[:r.pos])
		return out
	}
	out := make([]byte, r.cap)
	n := copy(out, r.buf[r.pos:])
	copy(out[n:], r.buf[:r.pos])
	return out
}

var ansiRegex = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]`)

// TailCleanLines strips ANSI escape sequences and returns the last n lines for LLM inspection.
func (r *RingBuffer) TailCleanLines(n int) string {
	if n <= 0 {
		n = 80
	}
	raw := string(r.Bytes())
	clean := ansiRegex.ReplaceAllString(raw, "")
	clean = strings.ReplaceAll(clean, "\r\n", "\n")
	clean = strings.ReplaceAll(clean, "\r", "\n")
	clean = strings.TrimRight(clean, "\n")
	lines := strings.Split(clean, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

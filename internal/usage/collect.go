package usage

import (
	"bytes"
	"sync"
)

// Collector reads an agent's output as it is written and turns what it
// has read into a usage report. One file per agent output format
// (parse_*.go); nothing else in this package knows a vendor.
type Collector interface {
	// Write is the agent's standard output, in any pieces.
	Write(p []byte) (int, error)
	// Report is the totals read so far; ok is false while nothing is
	// known (never a report of zeros). final says the output ended, so an
	// unfinished last line is read too; before that it waits for the rest.
	Report(final bool) (r Report, ok bool)
}

// lines feeds a line-oriented format to each, one complete line at a time,
// and keeps the unfinished end. Lines over maxLine are skipped.
type lines struct {
	mu   sync.Mutex
	buf  []byte
	each func(line []byte)
}

const maxLine = 1 << 20

func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			if len(l.buf) > maxLine {
				l.buf = l.buf[:0] // too long to be ours
			}
			return len(p), nil
		}
		if line := bytes.TrimSpace(l.buf[:i]); len(line) > 0 {
			l.each(line)
		}
		l.buf = l.buf[i+1:]
	}
}

// flush feeds the unfinished end as a line (the output ended without a
// newline).
func (l *lines) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if line := bytes.TrimSpace(l.buf); len(line) > 0 {
		l.each(line)
	}
	l.buf = nil
}

func ptr(n int64) *int64 { return &n }

func nonNeg(n int64) int64 {
	if n < 0 {
		return 0
	}
	return n
}

func validModel(m string) bool { return modelRe.MatchString(m) }

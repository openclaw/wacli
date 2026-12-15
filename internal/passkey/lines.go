package passkey

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
)

// ErrInputEnded is returned once the input has no more lines.
var ErrInputEnded = errors.New("input ended")

// LineReader hands lines from one input (the terminal) to whichever prompt
// is waiting for them, so successive prompts share a single reader.
//
// A line only goes to a prompt that is waiting when it arrives. A line typed
// after its prompt was cancelled (WhatsApp closed the pairing attempt, or a
// retry replaced the challenge) is dropped, so an answer meant for an old
// prompt can never be taken as the answer to a new one.
type LineReader struct {
	r     io.Reader
	start sync.Once

	mu     sync.Mutex
	active chan lineResult
	ended  error
}

type lineResult struct {
	line string
	err  error
}

// NewLineReader reads r line by line, starting on the first ReadLine.
func NewLineReader(r io.Reader) *LineReader {
	return &LineReader{r: r}
}

func (l *LineReader) pump() {
	scanner := bufio.NewScanner(l.r)
	// An assertion line is a few hundred bytes; allow plenty.
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		l.deliver(lineResult{line: scanner.Text()})
	}
	err := ErrInputEnded
	if scanErr := scanner.Err(); scanErr != nil {
		err = fmt.Errorf("read input: %w", scanErr)
	}
	l.mu.Lock()
	l.ended = err
	l.mu.Unlock()
	l.deliver(lineResult{err: err})
}

// deliver passes res to the waiting prompt, or drops it when none waits.
func (l *LineReader) deliver(res lineResult) {
	l.mu.Lock()
	ch := l.active
	l.active = nil
	l.mu.Unlock()
	if ch != nil {
		ch <- res
	}
}

// ReadLine waits for the next line typed while it waits, or until ctx ends.
func (l *LineReader) ReadLine(ctx context.Context) (string, error) {
	ch := make(chan lineResult, 1)
	l.mu.Lock()
	if l.ended != nil {
		err := l.ended
		l.mu.Unlock()
		return "", err
	}
	l.active = ch
	l.mu.Unlock()
	l.start.Do(func() { go l.pump() })

	select {
	case res := <-ch:
		return res.line, res.err
	case <-ctx.Done():
		l.mu.Lock()
		if l.active == ch {
			l.active = nil
		}
		l.mu.Unlock()
		return "", ctx.Err()
	}
}

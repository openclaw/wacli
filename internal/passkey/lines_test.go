package passkey

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestLineReaderHonoursContext(t *testing.T) {
	pr, _ := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewLineReader(pr).ReadLine(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

// TestLineReaderDropsAnswersForCancelledPrompts covers a retry: the answer
// to a prompt WhatsApp already closed must not become the answer to the next.
func TestLineReaderDropsAnswersForCancelledPrompts(t *testing.T) {
	pr, pw := io.Pipe()
	lines := NewLineReader(pr)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := lines.ReadLine(ctx); done <- err }()
	time.Sleep(20 * time.Millisecond) // let the first prompt start waiting
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("first prompt: %v, want context.Canceled", err)
	}

	// Typed for the cancelled prompt, before the next one asks.
	if _, err := io.WriteString(pw, "y\n"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)

	got := make(chan string, 1)
	go func() { line, _ := lines.ReadLine(context.Background()); got <- line }()
	time.Sleep(20 * time.Millisecond)
	if _, err := io.WriteString(pw, "fresh\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case line := <-got:
		if line != "fresh" {
			t.Fatalf("second prompt got %q, want the line typed after it asked", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second prompt never got its line")
	}
}

func TestLineReaderReportsEndOfInput(t *testing.T) {
	lines := NewLineReader(strings.NewReader("only\n"))
	if line, err := lines.ReadLine(context.Background()); err != nil || line != "only" {
		t.Fatalf("first read = %q, %v", line, err)
	}
	if _, err := lines.ReadLine(context.Background()); !errors.Is(err, ErrInputEnded) {
		t.Fatalf("second read error = %v, want ErrInputEnded", err)
	}
}

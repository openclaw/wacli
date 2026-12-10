package wa

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow/types/events"
)

// These cover the confirmation regression. whatsmeow handles a skippable
// handoff itself, so a confirmation that reaches wacli is one the user still
// has to accept. Sending it for them would hand WhatsApp the companion
// pairing material before a mismatched code could be rejected.
//
// Every case here must return before the client is touched, so a nil client
// is both safe and the point: reaching it would be the bug.

func TestConfirmPasskeyRefusesWithoutAnAsker(t *testing.T) {
	err := confirmPasskeyLinking(
		context.Background(), nil, ConnectOptions{},
		&events.PairPasskeyConfirmation{Code: "ABCD-EFGH"},
	)
	if err == nil {
		t.Fatal("expected a refusal when nobody can accept the code")
	}
	if !strings.Contains(err.Error(), "ABCD-EFGH") {
		t.Errorf("error %q should name the code so it is not lost", err)
	}
}

func TestConfirmPasskeyStopsWhenCodeIsRejected(t *testing.T) {
	var shown string
	err := confirmPasskeyLinking(
		context.Background(), nil,
		ConnectOptions{ConfirmPasskeyCode: func(_ context.Context, code string) (bool, error) {
			shown = code
			return false, nil
		}},
		&events.PairPasskeyConfirmation{Code: "WXYZ-1234"},
	)
	if err == nil {
		t.Fatal("a rejected code must stop linking")
	}
	if shown != "WXYZ-1234" {
		t.Errorf("code shown = %q, want WXYZ-1234", shown)
	}
	if !strings.Contains(err.Error(), "not accepted") {
		t.Errorf("error = %v, want it to say the code was not accepted", err)
	}
}

func TestConfirmPasskeyStopsWhenAskingFails(t *testing.T) {
	sentinel := errors.New("terminal closed")
	err := confirmPasskeyLinking(
		context.Background(), nil,
		ConnectOptions{ConfirmPasskeyCode: func(context.Context, string) (bool, error) {
			return false, sentinel
		}},
		&events.PairPasskeyConfirmation{Code: "ABCD-EFGH"},
	)
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want it to wrap %v", err, sentinel)
	}
}

func TestConfirmPasskeyRejectsEmptyConfirmation(t *testing.T) {
	err := confirmPasskeyLinking(context.Background(), nil, ConnectOptions{
		ConfirmPasskeyCode: func(context.Context, string) (bool, error) {
			t.Error("an empty confirmation must not reach the user")
			return true, nil
		},
	}, nil)
	if err == nil {
		t.Fatal("expected an error for an empty confirmation")
	}
}

// TestConfirmPasskeyCancelledContext checks a cancelled run stops rather than
// confirming on its own.
func TestConfirmPasskeyCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := confirmPasskeyLinking(ctx, nil, ConnectOptions{
		ConfirmPasskeyCode: func(ctx context.Context, _ string) (bool, error) {
			return false, ctx.Err()
		},
	}, &events.PairPasskeyConfirmation{Code: "ABCD-EFGH"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

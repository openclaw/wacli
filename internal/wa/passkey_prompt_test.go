package wa

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/passkey"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// These cover the stuck-prompt regression: a passkey prompt nobody answers
// must not stop the pairing loop from seeing WhatsApp end the attempt, and it
// must have stopped reading input once the loop moves on.

// waitingAuth blocks in Assert until its context ends, like a browser handoff
// nobody completes.
type waitingAuth struct {
	started   chan struct{}
	cancelled chan struct{}
}

func newWaitingAuth() *waitingAuth {
	return &waitingAuth{started: make(chan struct{}, 4), cancelled: make(chan struct{}, 4)}
}

func (w *waitingAuth) Name() string { return "waiting" }

func (w *waitingAuth) Assert(ctx context.Context, _ passkey.AssertRequest) (*passkey.AssertResult, error) {
	w.started <- struct{}{}
	<-ctx.Done()
	w.cancelled <- struct{}{}
	return nil, ctx.Err()
}

func passkeyRequest() whatsmeow.QRChannelItem {
	return whatsmeow.QRChannelItem{
		Event: whatsmeow.QRChannelEventPasskeyRequest,
		PasskeyRequest: &events.PairPasskeyRequest{PublicKey: &types.WebAuthnPublicKey{
			Challenge:     []byte("challenge"),
			RelyingPartID: "whatsapp.com",
		}},
	}
}

func runPairing(t *testing.T, opts ConnectOptions, qr chan whatsmeow.QRChannelItem) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		done <- waitForPairing(context.Background(), nil, opts, qr, nil, func() (string, error) {
			return "", errors.New("unused")
		})
	}()
	return done
}

func waitFor[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func TestPairingTimeoutEndsAnUnansweredBrowserPrompt(t *testing.T) {
	auth := newWaitingAuth()
	qr := make(chan whatsmeow.QRChannelItem, 4)
	done := runPairing(t, ConnectOptions{PasskeyAuthenticator: auth}, qr)

	qr <- passkeyRequest()
	waitFor(t, auth.started, "the prompt to start")
	qr <- whatsmeow.QRChannelTimeout

	if err := waitFor(t, done, "pairing to end"); err == nil {
		t.Fatal("pairing should end with the timeout error")
	}
	waitFor(t, auth.cancelled, "the prompt to be cancelled")
}

func TestPairingTimeoutEndsAnUnansweredCodeCheck(t *testing.T) {
	asked := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	opts := ConnectOptions{
		PasskeyAuthenticator: newWaitingAuth(),
		ConfirmPasskeyCode: func(ctx context.Context, _ string) (bool, error) {
			asked <- struct{}{}
			<-ctx.Done()
			cancelled <- struct{}{}
			return false, ctx.Err()
		},
	}
	qr := make(chan whatsmeow.QRChannelItem, 4)
	done := runPairing(t, opts, qr)

	qr <- whatsmeow.QRChannelItem{
		Event:               whatsmeow.QRChannelEventPasskeyResponse,
		PasskeyConfirmation: &events.PairPasskeyConfirmation{Code: "ABCD-EFGH"},
	}
	waitFor(t, asked, "the code check to start")
	close(qr)

	if err := waitFor(t, done, "pairing to end"); err == nil {
		t.Fatal("pairing should end when the channel closes")
	}
	waitFor(t, cancelled, "the code check to be cancelled")
}

// TestNewChallengeReplacesTheOldPrompt: a retry's challenge must not start
// until the prompt for the old one has stopped.
func TestNewChallengeReplacesTheOldPrompt(t *testing.T) {
	auth := newWaitingAuth()
	qr := make(chan whatsmeow.QRChannelItem, 4)
	done := runPairing(t, ConnectOptions{PasskeyAuthenticator: auth}, qr)

	qr <- passkeyRequest()
	waitFor(t, auth.started, "the first prompt")
	qr <- passkeyRequest()
	waitFor(t, auth.cancelled, "the first prompt to stop")
	waitFor(t, auth.started, "the second prompt")

	qr <- whatsmeow.QRChannelTimeout
	waitFor(t, done, "pairing to end")
	waitFor(t, auth.cancelled, "the second prompt to stop")
}

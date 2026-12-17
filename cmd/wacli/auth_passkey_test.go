package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/passkey"
)

func TestResolvePasskeyAuthenticatorDefaultsOff(t *testing.T) {
	// The default must stay fail-closed: no authenticator, so a passkey
	// challenge still aborts linking instead of signing silently.
	for _, mode := range []string{"", "off", "none", "OFF"} {
		auth, err := resolvePasskeyAuthenticator(authOptions{passkeyMode: mode}, nil)
		if err != nil {
			t.Fatalf("mode %q: %v", mode, err)
		}
		if auth != nil {
			t.Errorf("mode %q returned %s, want no authenticator", mode, auth.Name())
		}
	}
}

func TestResolvePasskeyAuthenticatorFIDO2(t *testing.T) {
	auth, err := resolvePasskeyAuthenticator(authOptions{
		passkeyMode:   "fido2",
		passkeyDevice: "/dev/hidraw9",
		passkeyPIN:    true,
	}, nil)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	key, ok := auth.(*passkey.FIDO2)
	if !ok {
		t.Fatalf("got %T, want *passkey.FIDO2", auth)
	}
	if key.Device != "/dev/hidraw9" {
		t.Errorf("device = %q, want /dev/hidraw9", key.Device)
	}
	if !key.RequirePIN {
		t.Error("RequirePIN not carried through")
	}
}

func TestResolvePasskeyAuthenticatorRejectsUnknownMode(t *testing.T) {
	_, err := resolvePasskeyAuthenticator(authOptions{passkeyMode: "yubikey"}, nil)
	if err == nil {
		t.Fatal("expected an error for an unknown mode")
	}
	if !strings.Contains(err.Error(), "off, browser or fido2") {
		t.Errorf("error %q should list the valid modes", err)
	}
}

func TestAuthPasskeyFlagsRegistered(t *testing.T) {
	cmd := newAuthCmd(&rootFlags{})
	for _, name := range []string{"passkey", "passkey-device", "passkey-origin", "passkey-pin"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("flag --%s is not registered", name)
		}
	}
	if got := cmd.Flags().Lookup("passkey").DefValue; got != "off" {
		t.Errorf("--passkey default = %q, want off", got)
	}
}

func TestResolvePasskeyAuthenticatorBrowser(t *testing.T) {
	for _, mode := range []string{"browser", "chrome", "bridge"} {
		auth, err := resolvePasskeyAuthenticator(authOptions{passkeyMode: mode}, nil)
		if err != nil {
			t.Fatalf("mode %q: %v", mode, err)
		}
		bridge, ok := auth.(*passkey.Browser)
		if !ok {
			t.Fatalf("mode %q gave %T, want *passkey.Browser", mode, auth)
		}
		// The bridge must have a terminal both ways, or it cannot show the
		// snippet or read the assertion back.
		if bridge.Out == nil || bridge.Lines == nil {
			t.Errorf("mode %q left the bridge without a terminal", mode)
		}
	}
}

// TestPasskeyConfirmerNeedsADeliberateYes covers the P1: anything but an
// explicit yes has to stop linking, because this prompt is the user's last
// chance to reject a code that does not match their phone.
func TestPasskeyConfirmerNeedsADeliberateYes(t *testing.T) {
	cases := []struct {
		answer string
		want   bool
	}{
		{"y\n", true},
		{"yes\n", true},
		{"YES\n", true},
		{" y \n", true},
		{"n\n", false},
		{"no\n", false},
		{"\n", false}, // a bare Enter is not acceptance
		{"", false},   // closed input is not acceptance
		{"maybe\n", false},
		{"ok\n", false},
	}
	for _, tc := range cases {
		t.Run(strings.TrimSpace(tc.answer), func(t *testing.T) {
			var stderr bytes.Buffer
			confirm := authPasskeyConfirmer(&stderr, passkey.NewLineReader(strings.NewReader(tc.answer)),
				out.NewEventWriter(io.Discard, false))
			got, err := confirm(context.Background(), "ABCD-EFGH")
			if err != nil {
				t.Fatalf("confirm: %v", err)
			}
			if got != tc.want {
				t.Errorf("answer %q accepted = %t, want %t", tc.answer, got, tc.want)
			}
			if !strings.Contains(stderr.String(), "ABCD-EFGH") {
				t.Error("the code was never shown to the user")
			}
		})
	}
}

// TestPasskeyConfirmerEmitsEventInsteadOfPrompt keeps --events parseable.
func TestPasskeyConfirmerEmitsEventInsteadOfPrompt(t *testing.T) {
	var stderr, stream bytes.Buffer
	confirm := authPasskeyConfirmer(&stderr, passkey.NewLineReader(strings.NewReader("y\n")),
		out.NewEventWriter(&stream, true))
	got, err := confirm(context.Background(), "ABCD-EFGH")
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if !got {
		t.Error("yes was not accepted")
	}
	if stderr.Len() != 0 {
		t.Errorf("prose %q went out while events were on", stderr.String())
	}
	var evt struct {
		Event string         `json:"event"`
		Data  map[string]any `json:"data"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(stream.Bytes()), &evt); err != nil {
		t.Fatalf("event is not one JSON line: %v", err)
	}
	if evt.Event != "passkey_code" || evt.Data["code"] != "ABCD-EFGH" {
		t.Errorf("event = %+v, want passkey_code carrying the code", evt)
	}
}

// TestPasskeyConfirmerStopsOnCancel keeps a signal from stranding the prompt.
func TestPasskeyConfirmerStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	confirm := authPasskeyConfirmer(io.Discard, passkey.NewLineReader(strings.NewReader("")),
		out.NewEventWriter(io.Discard, false))
	if _, err := confirm(ctx, "ABCD-EFGH"); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestPasskeyConfirmerAcceptsReplySentAsCodeIsPublished(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	lines := passkey.NewLineReader(pr)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// An earlier prompt has already started the reader.
	go func() { _, _ = io.WriteString(pw, "earlier\n") }()
	if _, err := lines.ReadLine(ctx); err != nil {
		t.Fatal(err)
	}

	events := out.NewEventWriter(writerFunc(func(p []byte) (int, error) {
		if _, err := io.WriteString(pw, "y\n"); err != nil {
			return 0, err
		}
		time.Sleep(20 * time.Millisecond) // let the reader hand the line on
		return len(p), nil
	}), true)

	ok, err := authPasskeyConfirmer(io.Discard, lines, events)(ctx, "ABCD-1234")
	if err != nil || !ok {
		t.Fatalf("confirm = %v, %v; want the reply to be taken", ok, err)
	}
}

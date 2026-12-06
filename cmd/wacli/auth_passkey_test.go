package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/openclaw/wacli/internal/passkey"
)

func TestResolvePasskeyAuthenticatorDefaultsOff(t *testing.T) {
	// The default must stay fail-closed: no authenticator, so a passkey
	// challenge still aborts linking instead of signing silently.
	for _, mode := range []string{"", "off", "none", "OFF"} {
		auth, err := resolvePasskeyAuthenticator(authOptions{passkeyMode: mode}, t.TempDir())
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
	}, t.TempDir())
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

func TestResolvePasskeyAuthenticatorSoftDefaultsToStore(t *testing.T) {
	store := t.TempDir()
	auth, err := resolvePasskeyAuthenticator(authOptions{passkeyMode: "soft"}, store)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	soft, ok := auth.(*passkey.Soft)
	if !ok {
		t.Fatalf("got %T, want *passkey.Soft", auth)
	}
	if want := filepath.Join(store, "passkey.json"); soft.Path != want {
		t.Errorf("path = %q, want %q", soft.Path, want)
	}
}

func TestResolvePasskeyAuthenticatorSoftExplicitFile(t *testing.T) {
	want := filepath.Join(t.TempDir(), "my-key.json")
	auth, err := resolvePasskeyAuthenticator(authOptions{
		passkeyMode: "soft",
		passkeyFile: want,
	}, t.TempDir())
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got := auth.(*passkey.Soft).Path; got != want {
		t.Errorf("path = %q, want %q", got, want)
	}
}

func TestResolvePasskeyAuthenticatorRejectsUnknownMode(t *testing.T) {
	_, err := resolvePasskeyAuthenticator(authOptions{passkeyMode: "yubikey"}, t.TempDir())
	if err == nil {
		t.Fatal("expected an error for an unknown mode")
	}
	if !strings.Contains(err.Error(), "off, browser, fido2 or soft") {
		t.Errorf("error %q should list the valid modes", err)
	}
}

func TestAuthPasskeyFlagsRegistered(t *testing.T) {
	cmd := newAuthCmd(&rootFlags{})
	for _, name := range []string{"passkey", "passkey-device", "passkey-file", "passkey-origin", "passkey-pin"} {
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
		auth, err := resolvePasskeyAuthenticator(authOptions{passkeyMode: mode}, t.TempDir())
		if err != nil {
			t.Fatalf("mode %q: %v", mode, err)
		}
		bridge, ok := auth.(*passkey.Browser)
		if !ok {
			t.Fatalf("mode %q gave %T, want *passkey.Browser", mode, auth)
		}
		// The bridge must have a terminal both ways, or it cannot show the
		// snippet or read the assertion back.
		if bridge.Out == nil || bridge.In == nil {
			t.Errorf("mode %q left the bridge without a terminal", mode)
		}
	}
}

package passkey

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// recordingSink captures the NDJSON events the bridge emits.
type recordingSink struct {
	on     bool
	events []string
	data   []map[string]any
}

func (r *recordingSink) Enabled() bool { return r.on }

func (r *recordingSink) Emit(event string, data map[string]any) error {
	r.events = append(r.events, event)
	r.data = append(r.data, data)
	return nil
}

// TestBrowserBridgeKeepsEventStreamClean covers the --events regression: prose
// and JavaScript on stderr break the NDJSON lifecycle stream that external
// renderers parse.
func TestBrowserBridgeKeepsEventStreamClean(t *testing.T) {
	challenge := []byte("challenge-for-the-event-stream")
	credID := []byte("credential")
	line, _ := fakeBrowserAssertion(t, challenge, "web.whatsapp.com", DefaultOrigin, credID)

	var out bytes.Buffer
	sink := &recordingSink{on: true}
	bridge := &Browser{Out: &out, In: strings.NewReader(line + "\n"), Events: sink}

	if _, err := bridge.Assert(context.Background(), AssertRequest{
		RPID:          "web.whatsapp.com",
		Challenge:     challenge,
		CredentialIDs: [][]byte{credID},
	}); err != nil {
		t.Fatalf("Assert: %v", err)
	}

	if out.Len() != 0 {
		t.Errorf("wrote %q to the stream; the handoff must go out as events", out.String())
	}
	if len(sink.events) != 1 || sink.events[0] != "passkey_handoff" {
		t.Fatalf("events = %v, want one passkey_handoff", sink.events)
	}
	snippet, _ := sink.data[0]["snippet"].(string)
	if !strings.Contains(snippet, "navigator.credentials.get") {
		t.Error("the handoff event carries no snippet to run")
	}
	// The event has to be one JSON object per line, or it is not NDJSON.
	raw, err := json.Marshal(sink.data[0])
	if err != nil {
		t.Fatalf("event payload does not marshal: %v", err)
	}
	if bytes.ContainsRune(raw, '\n') {
		t.Error("event payload spans several lines")
	}
}

// TestBrowserBridgePrintsWhenEventsAreOff keeps the terminal path working.
func TestBrowserBridgePrintsWhenEventsAreOff(t *testing.T) {
	challenge := []byte("challenge-for-the-terminal-path")
	credID := []byte("credential")
	line, _ := fakeBrowserAssertion(t, challenge, "web.whatsapp.com", DefaultOrigin, credID)

	var out bytes.Buffer
	bridge := &Browser{
		Out:    &out,
		In:     strings.NewReader(line + "\n"),
		Events: &recordingSink{on: false},
	}
	if _, err := bridge.Assert(context.Background(), AssertRequest{
		RPID:          "web.whatsapp.com",
		Challenge:     challenge,
		CredentialIDs: [][]byte{credID},
	}); err != nil {
		t.Fatalf("Assert: %v", err)
	}
	if !strings.Contains(out.String(), "navigator.credentials.get") {
		t.Error("the snippet never reached the terminal")
	}
}

// TestFIDO2RefusesDiscoverableCredentials covers the empty-rawId regression:
// fido2-assert reports no credential ID for a resident key, so an assertion
// made that way would reach WhatsApp with an empty ID and fail obscurely.
func TestFIDO2RefusesDiscoverableCredentials(t *testing.T) {
	key := &FIDO2{Device: "/dev/hidraw9", AssertBin: "/nonexistent", TokenBin: "/nonexistent"}
	_, err := key.Assert(context.Background(), AssertRequest{
		RPID:           "web.whatsapp.com",
		ClientDataHash: make([]byte, 32),
		// No CredentialIDs: the server would accept any resident credential.
	})
	if err == nil {
		t.Fatal("expected a refusal rather than an assertion with no credential id")
	}
	if !strings.Contains(err.Error(), "discoverable") {
		t.Errorf("error = %v, want it to name the discoverable-credential case", err)
	}
}

// TestSoftNarrowsPermissiveKeyFile covers the file-mode regression: os.WriteFile
// keeps the mode of a file that already exists, so a key restored from a
// backup could stay readable by other local users.
func TestSoftNarrowsPermissiveKeyFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are a POSIX concern")
	}
	path := filepath.Join(t.TempDir(), "passkey.json")

	// Create the credential, then loosen the file as a copy or restore would.
	if _, err := (&Soft{Path: path}).Load("web.whatsapp.com"); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("chmod: %v", err)
	}

	if _, err := (&Soft{Path: path}).Load("web.whatsapp.com"); err != nil {
		t.Fatalf("second Load: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		t.Errorf("key file is %#o after loading; it must not be readable by others", perm)
	}
}

// TestSoftKeepsKeyPrivateOnRewrite checks the mode survives a signature, which
// rewrites the file to store the counter.
func TestSoftKeepsKeyPrivateOnRewrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are a POSIX concern")
	}
	path := filepath.Join(t.TempDir(), "passkey.json")
	soft := &Soft{Path: path}
	if _, err := soft.Assert(context.Background(), AssertRequest{
		RPID:           "web.whatsapp.com",
		ClientDataHash: make([]byte, 32),
	}); err != nil {
		t.Fatalf("Assert: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("key file is %#o after signing, want 0600", perm)
	}
}

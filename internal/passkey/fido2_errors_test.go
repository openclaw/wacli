package passkey

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeTool writes an executable shell script standing in for a libfido2 tool.
func fakeTool(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script stand-ins need a POSIX shell")
	}
	path := filepath.Join(t.TempDir(), "tool")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func twoCredentials() AssertRequest {
	return AssertRequest{
		RPID:           "web.whatsapp.com",
		ClientDataHash: make([]byte, 32),
		CredentialIDs:  [][]byte{[]byte("first"), []byte("second")},
	}
}

// TestFIDO2DevicesKeepsMacIdentifiers: fido2-token lists a macOS key as an
// ioreg:// URL, which contains a colon of its own and no /dev/ prefix.
func TestFIDO2DevicesKeepsMacIdentifiers(t *testing.T) {
	token := fakeTool(t, `cat <<'OUT'
ioreg://4294971123: vendor=0x1050, product=0x0407 (Yubico YubiKey OTP+FIDO+CCID)
/dev/hidraw3: vendor=0x1050, product=0x0407 (Yubico YubiKey OTP+FIDO+CCID)
OUT`)
	devices, err := (&FIDO2{TokenBin: token}).Devices(context.Background())
	if err != nil {
		t.Fatalf("Devices: %v", err)
	}
	want := []string{"ioreg://4294971123", "/dev/hidraw3"}
	if strings.Join(devices, "|") != strings.Join(want, "|") {
		t.Fatalf("devices = %q, want %q", devices, want)
	}
}

// TestFIDO2MissingToolIsNotACredentialMiss: a tool that cannot start must
// say so, not claim the key holds no matching credential.
func TestFIDO2MissingToolIsNotACredentialMiss(t *testing.T) {
	key := &FIDO2{Device: "/dev/hidraw9", AssertBin: filepath.Join(t.TempDir(), "missing-fido2-assert")}
	_, err := key.Assert(context.Background(), twoCredentials())
	var miss *ErrNoCredential
	if err == nil || errors.As(err, &miss) {
		t.Fatalf("error = %v, want the start failure rather than a credential miss", err)
	}
	if !strings.Contains(err.Error(), "fido2-assert") {
		t.Errorf("error %q should name fido2-assert", err)
	}
}

// TestFIDO2PINFailureStopsAtOnce: a wrong PIN is not a reason to try the
// next credential, and the user needs to see the PIN error itself.
func TestFIDO2PINFailureStopsAtOnce(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	assert := fakeTool(t, `echo x >> "`+calls+`"; echo "fido2-assert: fido_dev_get_assert: FIDO_ERR_PIN_INVALID" >&2; exit 1`)
	_, err := (&FIDO2{Device: "/dev/hidraw9", AssertBin: assert}).Assert(context.Background(), twoCredentials())
	var miss *ErrNoCredential
	if err == nil || errors.As(err, &miss) || !strings.Contains(err.Error(), "FIDO_ERR_PIN_INVALID") {
		t.Fatalf("error = %v, want the PIN error", err)
	}
	if n := countLines(t, calls); n != 1 {
		t.Errorf("fido2-assert ran %d times, want 1", n)
	}
}

// TestFIDO2CredentialMissTriesEveryID: only libfido2's no-credentials result
// moves on, and when every ID misses the caller gets ErrNoCredential.
func TestFIDO2CredentialMissTriesEveryID(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	assert := fakeTool(t, `echo x >> "`+calls+`"; echo "fido2-assert: fido_dev_get_assert: FIDO_ERR_NO_CREDENTIALS" >&2; exit 1`)
	_, err := (&FIDO2{Device: "/dev/hidraw9", AssertBin: assert}).Assert(context.Background(), twoCredentials())
	var miss *ErrNoCredential
	if !errors.As(err, &miss) {
		t.Fatalf("error = %v, want ErrNoCredential", err)
	}
	if n := countLines(t, calls); n != 2 {
		t.Errorf("fido2-assert ran %d times, want 2", n)
	}
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return strings.Count(string(b), "\n")
}

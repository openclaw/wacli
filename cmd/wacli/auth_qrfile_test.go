package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openclaw/wacli/internal/out"
)

func TestAuthQRFileWriterSavesPNGAndReportsPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qr.png")
	var events, stderr bytes.Buffer
	write := authQRFileWriter(path, &stderr, out.NewEventWriter(&events, true))
	write("2@first-code")
	first, err := os.ReadFile(path)
	if err != nil || !bytes.HasPrefix(first, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("not a PNG at %s (%v)", path, err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 0600", info.Mode().Perm())
	}
	write("2@second-code")
	second, _ := os.ReadFile(path)
	if bytes.Equal(first, second) {
		t.Fatal("a new QR code did not replace the file")
	}
	lines := strings.Split(strings.TrimSpace(events.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("events: %q", events.String())
	}
	var ev struct {
		Event string         `json:"event"`
		Data  map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &ev); err != nil {
		t.Fatalf("event %q: %v", lines[1], err)
	}
	if !strings.Contains(lines[1], `"qr_file"`) || !strings.Contains(lines[1], path) || strings.Contains(events.String(), "second-code") {
		t.Fatalf("event %q should carry the path, not the code", lines[1])
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr with events on: %q", stderr.String())
	}
}

func TestAuthQRFileNeedsPNG(t *testing.T) {
	if _, err := validateAuthOptions(&rootFlags{}, authOptions{qrFormat: "terminal", qrFile: "/tmp/x.png"}); err == nil {
		t.Fatal("--qr-file without --qr-format png should fail")
	}
	if got := authQRFilePath("/store", ""); got != filepath.Join("/store", qrFileName) {
		t.Fatalf("default path %q", got)
	}
}

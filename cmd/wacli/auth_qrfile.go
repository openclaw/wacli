package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/openclaw/wacli/internal/fsutil"
	"github.com/openclaw/wacli/internal/out"
	"rsc.io/qr"
)

// qrFileName is where `auth --qr-format png` keeps the current QR code when
// --qr-file is not given: inside the store, owner-only.
const qrFileName = "link-qr.png"

func authQRFilePath(storeDir, flagPath string) string {
	if flagPath != "" {
		return flagPath
	}
	return filepath.Join(storeDir, qrFileName)
}

// authQRFileWriter saves every QR code WhatsApp issues as a PNG at path
// (replacing the previous one) so an agent can hand the user the file
// instead of a terminal drawing it can't show. The QR links only this
// computer, so the file is not a secret for anyone else, but it is still
// owner-only and removed when auth ends.
func authQRFileWriter(path string, stderr io.Writer, events *out.EventWriter) func(string) {
	seq := 0
	return func(code string) {
		c, err := qr.Encode(code, qr.M)
		if err != nil {
			fmt.Fprintf(stderr, "could not draw the QR code: %v\n", err)
			return
		}
		c.Scale = 10
		if err := fsutil.WritePrivateFileAtomic(path, c.PNG()); err != nil {
			fmt.Fprintf(stderr, "could not save the QR code to %s: %v\n", path, err)
			return
		}
		seq++
		if events.Enabled() {
			_ = events.Emit("qr_file", map[string]any{"path": path, "seq": seq})
			return
		}
		if seq == 1 {
			fmt.Fprintf(stderr, "\nQR code saved to %s\nOpen it and scan it with WhatsApp > Linked Devices > Link a Device.\n", path)
		} else {
			fmt.Fprintf(stderr, "New QR code in %s (the previous one expired): open it again.\n", path)
		}
	}
}

func removeQRFile(path string) {
	if path != "" {
		_ = os.Remove(path)
	}
}

package wa

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
)

func TestStreamingDecryptionRejectsMalformedPadding(t *testing.T) {
	key, iv := make([]byte, 32), make([]byte, aes.BlockSize)
	for _, kind := range []string{"zero", "mismatched", "oversized"} {
		t.Run(kind, func(t *testing.T) {
			block := make([]byte, aes.BlockSize)
			switch kind {
			case "mismatched":
				block[14], block[15] = 3, 2
			case "oversized":
				block[15] = 17
			}
			aesBlock, err := aes.NewCipher(key)
			if err != nil {
				t.Fatal(err)
			}
			cipher.NewCBCEncrypter(aesBlock, iv).CryptBlocks(block, block)
			file, err := os.CreateTemp(t.TempDir(), "padding")
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if _, err := file.Write(block); err != nil {
				t.Fatal(err)
			}
			if _, _, err := decryptDirectMediaInPlace(context.Background(), file, int64(len(block)), key, iv); err == nil || !strings.Contains(err.Error(), "padding") {
				t.Fatalf("malformed %s padding accepted: %v", kind, err)
			}
		})
	}
}

func TestDownloadMediaDirectToFileRejectsTamperedOrBrokenMediaWithoutLeftovers(t *testing.T) {
	const size = 3*1024*1024 + 5
	wrong := bytes.Repeat([]byte{1}, 32)
	for _, tc := range []struct {
		name     string
		flipAt   int64
		encHash  func(enc []byte) []byte
		fileHash func(plain []byte) []byte
		length   uint64
		handler  func(m streamedMedia) func(http.ResponseWriter, *http.Request)
		want     error
		contains string
	}{
		{name: "ciphertext digest", encHash: func([]byte) []byte { return wrong }, want: whatsmeow.ErrInvalidMediaEncSHA256},
		// With no ciphertext digest to compare (the retry path), the HMAC catches the tamper.
		{name: "hmac", flipAt: 1234567, encHash: func([]byte) []byte { return nil }, want: whatsmeow.ErrInvalidMediaHMAC},
		{name: "plaintext digest", fileHash: func([]byte) []byte { return wrong }, want: whatsmeow.ErrInvalidMediaSHA256},
		{name: "length", length: size + 1, want: whatsmeow.ErrFileLengthMismatch},
		{name: "truncated body", handler: func(m streamedMedia) func(http.ResponseWriter, *http.Request) {
			return func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", strconv.FormatInt(m.encryptedSize(), 10))
				_, _ = w.Write(make([]byte, 1<<20))
			}
		}, contains: "unexpected EOF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newStreamedMedia(size)
			if tc.flipAt != 0 {
				m.flipAt = tc.flipAt
			}
			var h func(http.ResponseWriter, *http.Request)
			if tc.handler != nil {
				h = tc.handler(m)
			}
			encSum, fileSum := serveStreamedMedia(t, m, h)
			if tc.encHash != nil {
				encSum = tc.encHash(encSum)
			}
			if tc.fileHash != nil {
				fileSum = tc.fileHash(fileSum)
			}
			length := uint64(size)
			if tc.length != 0 {
				length = tc.length
			}
			dir := t.TempDir()
			_, err := DownloadMediaDirectToFile(context.Background(), "/video", encSum, fileSum, m.key, length, "video", filepath.Join(dir, "video.mp4"), 0)
			if err == nil {
				t.Fatalf("download succeeded, want rejection")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if tc.contains != "" && !strings.Contains(err.Error(), tc.contains) {
				t.Fatalf("error = %v, want it to mention %q", err, tc.contains)
			}
			assertOnlyFile(t, dir, "")
		})
	}
}

func TestMacTailWriterMatchesWholeBufferHMAC(t *testing.T) {
	data := make([]byte, 1000)
	fillPlain(3, data)
	key := bytes.Repeat([]byte{9}, 32)
	want := hmac.New(sha256.New, key)
	want.Write(data[:len(data)-mediaHMACLength])
	for _, sizes := range [][]int{{1000}, {1, 2, 3, 4, 5, 6, 7}, {9, 1, 990}, {995, 1, 1, 1, 1, 1}, {500, 3, 497}} {
		got := hmac.New(sha256.New, key)
		w := &macTailWriter{h: got}
		off := 0
		for i := 0; off < len(data); i++ {
			step := sizes[i%len(sizes)]
			end := min(off+step, len(data))
			_, _ = w.Write(data[off:end])
			off = end
		}
		if !bytes.Equal(got.Sum(nil), want.Sum(nil)) || !bytes.Equal(w.tag(), data[len(data)-mediaHMACLength:]) {
			t.Fatalf("chunking %v: HMAC or tag differs from the whole-buffer reference", sizes)
		}
	}
}

// A 101 MiB file is refused under the default 100 MiB cap, whether the length is
// announced by the message, by the Content-Length header or only discovered
// while streaming, and accepted under a raised cap.
func TestDownloadMediaDirectToFileHonorsSizeCap(t *testing.T) {
	const mib = 1024 * 1024
	const size = 101 * mib
	for _, tc := range []struct {
		name          string
		length        uint64
		contentLength bool
		// headerOnly sends the headers and then holds the body open, so only
		// the Content-Length check can end the download promptly.
		headerOnly  bool
		maxSize     int64
		want        string
		wantRequest bool
	}{
		{name: "announced length over default", length: size, contentLength: true, want: "media too large (105906176 bytes); maximum download size is 104857600 bytes"},
		{name: "content length over default", contentLength: true, headerOnly: true, want: "media too large (more than 104857600 bytes); maximum download size is 104857600 bytes", wantRequest: true},
		{name: "streamed body over default", want: "media too large (more than 104857600 bytes); maximum download size is 104857600 bytes", wantRequest: true},
		{name: "raised cap", length: size, contentLength: true, maxSize: 200 * mib, wantRequest: true},
		{name: "raised cap without length", maxSize: 200 * mib, wantRequest: true},
		{name: "cap one byte short", length: size, contentLength: true, maxSize: size - 1, want: "media too large (105906176 bytes); maximum download size is 105906175 bytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.headerOnly {
				// Without the Content-Length check the download would wait on the
				// held body; end that failure quickly.
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
			}
			m := newStreamedMedia(size)
			var requests atomic.Int32
			encSum, fileSum := serveStreamedMedia(t, m, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if tc.contentLength {
					w.Header().Set("Content-Length", strconv.FormatInt(m.encryptedSize(), 10))
				}
				if tc.headerOnly {
					w.WriteHeader(http.StatusOK)
					w.(http.Flusher).Flush()
					<-r.Context().Done()
					return
				}
				_, _, _ = m.writeTo(w)
			})
			dir := t.TempDir()
			start := time.Now()
			n, err := DownloadMediaDirectToFile(ctx, "/doc", encSum, fileSum, m.key, tc.length, "video", filepath.Join(dir, "doc.pdf"), tc.maxSize)
			elapsed := time.Since(start)
			if (requests.Load() > 0) != tc.wantRequest {
				t.Fatalf("server requests = %d, want request %v", requests.Load(), tc.wantRequest)
			}
			if tc.want != "" {
				if err == nil || err.Error() != tc.want {
					t.Fatalf("error = %v, want %q", err, tc.want)
				}
				if tc.headerOnly && elapsed > time.Second {
					t.Fatalf("refused after %s, want before reading the body", elapsed)
				}
				assertOnlyFile(t, dir, "")
				return
			}
			if err != nil || n != size {
				t.Fatalf("download = %d, %v; want %d bytes", n, err, size)
			}
			assertOnlyFile(t, dir, "doc.pdf")
		})
	}
}

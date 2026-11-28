package wa

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
)

// streamedMedia is synthetic encrypted media generated on the fly, so a test can
// serve hundreds of MiB without holding the file (plain or encrypted) in memory.
type streamedMedia struct {
	size      int64
	key       []byte
	mediaType whatsmeow.MediaType
	// flipAt, when >= 0, flips one ciphertext byte at that offset after the
	// digests were computed (an in-transit tamper).
	flipAt int64
}

func newStreamedMedia(size int64) streamedMedia {
	return streamedMedia{size: size, key: bytes.Repeat([]byte{7}, 32), mediaType: whatsmeow.MediaVideo, flipAt: -1}
}

func (m streamedMedia) encryptedSize() int64 {
	return (m.size/aes.BlockSize+1)*aes.BlockSize + mediaHMACLength
}

func fillPlain(off int64, p []byte) {
	for i := range p {
		p[i] = byte((off + int64(i)) % 251)
	}
}

// writeTo writes ciphertext+MAC to w and returns the encrypted and plaintext digests.
func (m streamedMedia) writeTo(w io.Writer) (encSum, fileSum []byte, err error) {
	iv, cipherKey, macKey := directMediaKeys(m.key, m.mediaType)
	block, err := aes.NewCipher(cipherKey)
	if err != nil {
		return nil, nil, err
	}
	enc := cipher.NewCBCEncrypter(block, iv)
	mac := hmac.New(sha256.New, macKey)
	mac.Write(iv)
	encHash, plainHash := sha256.New(), sha256.New()
	buf := make([]byte, 64*1024)
	var off, encOff int64
	emit := func(c []byte) error {
		enc.CryptBlocks(c, c)
		mac.Write(c)
		encHash.Write(c)
		if m.flipAt >= encOff && m.flipAt < encOff+int64(len(c)) {
			c[m.flipAt-encOff] ^= 1
		}
		encOff += int64(len(c))
		_, err := w.Write(c)
		return err
	}
	for off+int64(len(buf)) <= m.size {
		fillPlain(off, buf)
		plainHash.Write(buf)
		off += int64(len(buf))
		if err := emit(buf); err != nil {
			return nil, nil, err
		}
	}
	rest := int(m.size - off)
	fillPlain(off, buf[:rest])
	plainHash.Write(buf[:rest])
	whole := rest / aes.BlockSize * aes.BlockSize
	pad := aes.BlockSize - (rest - whole)
	last := append(buf[:rest:rest], bytes.Repeat([]byte{byte(pad)}, pad)...)
	if err := emit(last); err != nil {
		return nil, nil, err
	}
	tag := mac.Sum(nil)[:mediaHMACLength]
	encHash.Write(tag)
	if _, err := w.Write(tag); err != nil {
		return nil, nil, err
	}
	return encHash.Sum(nil), plainHash.Sum(nil), nil
}

func serveStreamedMedia(t *testing.T, m streamedMedia, handler func(http.ResponseWriter, *http.Request)) (encSum, fileSum []byte) {
	t.Helper()
	clean := m
	clean.flipAt = -1
	encSum, fileSum, err := clean.writeTo(io.Discard)
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	if handler == nil {
		handler = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.FormatInt(m.encryptedSize(), 10))
			_, _, _ = m.writeTo(w)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(handler))
	t.Cleanup(server.Close)
	oldBase := directMediaBaseURL
	directMediaBaseURL = server.URL
	t.Cleanup(func() { directMediaBaseURL = oldBase })
	return encSum, fileSum
}

// peakHeapDuring samples the live heap while fn runs and returns the peak above
// the level measured just before it started.
func peakHeapDuring(fn func()) uint64 {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	base, peak := ms.HeapInuse, ms.HeapInuse
	var mu sync.Mutex
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				var s runtime.MemStats
				runtime.ReadMemStats(&s)
				mu.Lock()
				peak = max(peak, s.HeapInuse)
				mu.Unlock()
			}
		}
	}()
	fn()
	close(done)
	<-stopped
	if peak < base {
		return 0
	}
	return peak - base
}

func fileSHA256(t *testing.T, path string) ([]byte, int64) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open output: %v", err)
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		t.Fatalf("hash output: %v", err)
	}
	return h.Sum(nil), n
}

func assertOnlyFile(t *testing.T, dir, name string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if name == "" && len(names) == 0 {
		return
	}
	if len(names) != 1 || names[0] != name {
		t.Fatalf("directory holds %v, want only %q (no temporary left behind)", names, name)
	}
}

func TestDownloadMediaDirectToFileStreamsLargeMediaWithConstantMemory(t *testing.T) {
	const mib = 1024 * 1024
	peaks := map[int64]uint64{}
	for _, size := range []int64{1 * mib, 150 * mib} {
		m := newStreamedMedia(size)
		encSum, fileSum := serveStreamedMedia(t, m, nil)
		dir := t.TempDir()
		target := filepath.Join(dir, "video.mp4")
		var n int64
		var err error
		peaks[size] = peakHeapDuring(func() {
			n, err = DownloadMediaDirectToFile(context.Background(), "/video", encSum, fileSum, m.key, uint64(size), "video", target, 200*mib)
		})
		if err != nil {
			t.Fatalf("%d MiB: DownloadMediaDirectToFile: %v", size/mib, err)
		}
		if n != size {
			t.Fatalf("%d MiB: bytes = %d, want %d", size/mib, n, size)
		}
		got, gotN := fileSHA256(t, target)
		if gotN != size || !bytes.Equal(got, fileSum) {
			t.Fatalf("%d MiB: output %d bytes sha %x, want %d bytes sha %x", size/mib, gotN, got, size, fileSum)
		}
		assertOnlyFile(t, dir, "video.mp4")
	}
	t.Logf("peak live heap: %.1f MiB for 1 MiB, %.1f MiB for 150 MiB", float64(peaks[1*mib])/mib, float64(peaks[150*mib])/mib)
	if peaks[150*mib] > 16*mib {
		t.Fatalf("peak live heap %.1f MiB for 150 MiB: memory grows with the file", float64(peaks[150*mib])/mib)
	}
}

// midBodyWriter runs check once, after half of the body was written and flushed.
type midBodyWriter struct {
	w       http.ResponseWriter
	half    int64
	written int64
	check   func()
}

func (m *midBodyWriter) Write(p []byte) (int, error) {
	n, err := m.w.Write(p)
	before := m.written
	m.written += int64(n)
	if before < m.half && m.written >= m.half {
		m.w.(http.Flusher).Flush()
		m.check()
	}
	return n, err
}

// The direct download decrypts in place: one temporary holds the ciphertext and
// then the plaintext, so the disk never holds more than the encrypted size.
func TestDownloadMediaDirectToFileUsesOneTemporary(t *testing.T) {
	const size = 32 * 1024 * 1024
	m := newStreamedMedia(size)
	dir := t.TempDir()
	midBodyNames := make(chan []string, 1)
	encSum, fileSum := serveStreamedMedia(t, m, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.FormatInt(m.encryptedSize(), 10))
		mw := &midBodyWriter{w: w, half: m.encryptedSize() / 2, check: func() {
			entries, _ := os.ReadDir(dir)
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			midBodyNames <- names
		}}
		_, _, _ = m.writeTo(mw)
	})

	// Sample the directory through both passes: file count and bytes on disk.
	var peakFiles int
	var peakBytes int64
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-done:
				return
			default:
			}
			entries, _ := os.ReadDir(dir)
			var total int64
			for _, e := range entries {
				if info, err := e.Info(); err == nil {
					total += info.Size()
				}
			}
			peakFiles = max(peakFiles, len(entries))
			peakBytes = max(peakBytes, total)
			time.Sleep(time.Millisecond)
		}
	}()
	n, err := DownloadMediaDirectToFile(context.Background(), "/video", encSum, fileSum, m.key, size, "video", filepath.Join(dir, "video.mp4"), 0)
	close(done)
	<-stopped
	if err != nil || n != size {
		t.Fatalf("download = %d, %v; want %d bytes", n, err, size)
	}
	var midBody []string
	select {
	case midBody = <-midBodyNames:
	default:
		t.Fatal("server never reached the middle of the body")
	}
	if len(midBody) != 1 || !strings.HasPrefix(midBody[0], ".wacli-download-") {
		t.Fatalf("directory mid-body holds %v, want a single .wacli-download- temporary", midBody)
	}
	t.Logf("peak in target dir: %d file(s), %d bytes (encrypted %d, plain %d)", peakFiles, peakBytes, m.encryptedSize(), int64(size))
	if peakFiles > 1 || peakBytes > m.encryptedSize() {
		t.Fatalf("peak in target dir: %d files, %d bytes; want one file of at most %d bytes", peakFiles, peakBytes, m.encryptedSize())
	}
	got, gotN := fileSHA256(t, filepath.Join(dir, "video.mp4"))
	if gotN != size || !bytes.Equal(got, fileSum) {
		t.Fatalf("output %d bytes sha %x, want %d bytes sha %x", gotN, got, size, fileSum)
	}
	assertOnlyFile(t, dir, "video.mp4")
}

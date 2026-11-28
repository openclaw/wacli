package wa

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/openclaw/wacli/internal/fsutil"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/socket"
	"go.mau.fi/whatsmeow/util/hkdfutil"
)

// MaxMediaDownloadSize is the default download cap. Every download path streams
// to disk with constant memory; callers may pass a larger cap per download.
const MaxMediaDownloadSize = 100 * 1024 * 1024

var directMediaBaseURL = "https://mmg.whatsapp.net"

var directMediaHTTPClient = newDirectMediaHTTPClient()

// directMediaStallTimeout is how long the direct download waits for the next
// body byte before reporting a dead connection. It bounds silence, never the
// total duration, so a slow but moving download always completes.
var directMediaStallTimeout = 30 * time.Second

// directMediaChunk is the I/O buffer for both passes (a multiple of the AES block).
const directMediaChunk = 64 * 1024

func newDirectMediaHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 10 * time.Second
	return &http.Client{
		Transport: transport,
	}
}

// WhatsApp writes encrypted media as padded ciphertext plus a 10-byte MAC before
// truncating and decrypting it in place.
const maxEncryptedMediaDownloadOverhead = 16 + 10

// mediaDownloadMax resolves a caller cap; zero or negative means the default.
func mediaDownloadMax(maxSize int64) int64 {
	if maxSize <= 0 {
		return MaxMediaDownloadSize
	}
	return maxSize
}

func mediaTooLarge(size, maxSize int64) error {
	return fmt.Errorf("media too large (%d bytes); maximum download size is %d bytes", size, maxSize)
}

// mediaTooLargeStreaming reports a body that passed the cap while downloading,
// before its final size was known.
func mediaTooLargeStreaming(maxSize int64) error {
	return fmt.Errorf("media too large (more than %d bytes); maximum download size is %d bytes", maxSize, maxSize)
}

// checkMediaDownloadLength refuses media whose announced length exceeds the cap
// before any byte is downloaded. Zero means the length is unknown.
func checkMediaDownloadLength(fileLength uint64, maxSize int64) error {
	if fileLength > uint64(maxSize) {
		return fmt.Errorf("media too large (%d bytes); maximum download size is %d bytes", fileLength, maxSize)
	}
	return nil
}

// MediaDownloadStalledError reports a direct download whose connection went
// silent: no body byte arrived for After, with Bytes already received.
type MediaDownloadStalledError struct {
	After time.Duration
	Bytes int64
}

func (e *MediaDownloadStalledError) Error() string {
	return fmt.Sprintf("download stalled: no bytes for %s after %d bytes", e.After, e.Bytes)
}

func MediaTypeFromString(mediaType string) (whatsmeow.MediaType, error) {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image":
		return whatsmeow.MediaImage, nil
	case "video":
		return whatsmeow.MediaVideo, nil
	case "gif":
		// WhatsApp gifs are video messages with a gif-playback hint;
		// they are stored and encrypted as regular videos.
		return whatsmeow.MediaVideo, nil
	case "audio":
		return whatsmeow.MediaAudio, nil
	case "document":
		return whatsmeow.MediaDocument, nil
	case "sticker":
		return whatsmeow.MediaImage, nil
	default:
		return "", fmt.Errorf("unsupported media type: %s", mediaType)
	}
}

// DownloadMediaToFile downloads through the connected session. maxSize caps the
// media in bytes (0 means MaxMediaDownloadSize), checked against the announced
// length before the download and against the bytes written while it runs.
func (c *Client) DownloadMediaToFile(ctx context.Context, directPath string, encFileHash, fileHash, mediaKey []byte, fileLength uint64, mediaType, mmsType string, targetPath string, maxSize int64) (int64, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return 0, fmt.Errorf("not connected")
	}
	if strings.TrimSpace(directPath) == "" {
		return 0, fmt.Errorf("direct path is required")
	}
	mt, err := MediaTypeFromString(mediaType)
	if err != nil {
		return 0, err
	}

	if err := fsutil.EnsureWritableDir(filepath.Dir(targetPath)); err != nil {
		return 0, fmt.Errorf("create output dir: %w", err)
	}

	tmpFile, err := os.CreateTemp(filepath.Dir(targetPath), ".wacli-download-*")
	if err != nil {
		return 0, fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmpFile.Name()
	success := false
	defer func() {
		_ = tmpFile.Close()
		if !success {
			_ = os.Remove(tmpName)
		}
	}()

	maxSize = mediaDownloadMax(maxSize)
	if err := checkMediaDownloadLength(fileLength, maxSize); err != nil {
		return 0, err
	}

	// whatsmeow writes the ciphertext to the file, validates it and decrypts in
	// place, so memory stays constant; the wrapper enforces the cap on the way.
	limitedFile := &limitedDownloadFile{File: tmpFile, max: maxSize + maxEncryptedMediaDownloadOverhead, userMax: maxSize}
	if err := cli.DownloadMediaWithPathToFile(ctx, directPath, encFileHash, fileHash, mediaKey, mt, mmsType, false, limitedFile); err != nil {
		return 0, err
	}
	info, err := tmpFile.Stat()
	if err != nil {
		return 0, fmt.Errorf("stat temp media file: %w", err)
	}
	if info.Size() > maxSize {
		return 0, mediaTooLarge(info.Size(), maxSize)
	}
	if err := tmpFile.Sync(); err != nil {
		return 0, fmt.Errorf("flush temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return 0, fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		return 0, fmt.Errorf("move media file: %w", err)
	}
	success = true

	info, err = os.Stat(targetPath)
	if err != nil {
		return 0, fmt.Errorf("stat output file: %w", err)
	}
	return info.Size(), nil
}

// DownloadRetriedMediaToFile accepts a path from a successfully decrypted retry
// notification. Re-uploaded ciphertext can differ, but the original plaintext
// digest and media-key HMAC must still authenticate the downloaded bytes.
func (c *Client) DownloadRetriedMediaToFile(ctx context.Context, directPath string, fileHash, mediaKey []byte, fileLength uint64, mediaType, targetPath string, maxSize int64) (int64, error) {
	if len(fileHash) != sha256.Size || len(mediaKey) != 32 {
		return 0, fmt.Errorf("media retry requires the original SHA-256 digest and 32-byte media key")
	}
	// The streaming downloader treats a nil ciphertext hash as unencrypted media
	// and skips MAC extraction. The direct downloader preserves that validation.
	return DownloadMediaDirectToFile(ctx, directPath, nil, fileHash, mediaKey, fileLength, mediaType, targetPath, maxSize)
}

// DownloadMediaDirectToFile downloads and decrypts media in two streaming
// passes with constant memory and a single temporary file. Pass one copies the
// HTTP body to the temporary while hashing the ciphertext (encFileHash) and
// computing the media HMAC; pass two decrypts that temporary chunk by chunk in
// place while hashing the plaintext (fileHash), then truncates away the padding
// and MAC. The temporary lives in the target directory, so the download needs
// disk for the encrypted size only. The target appears only after the MAC, both
// digests and the length check out; on any error the temporary is removed.
// maxSize caps the media in bytes (0 means MaxMediaDownloadSize), checked
// against the announced length first and against the body while it streams.
func DownloadMediaDirectToFile(ctx context.Context, directPath string, encFileHash, fileHash, mediaKey []byte, fileLength uint64, mediaType string, targetPath string, maxSize int64) (int64, error) {
	if strings.TrimSpace(directPath) == "" {
		return 0, fmt.Errorf("direct path is required")
	}
	mt, err := MediaTypeFromString(mediaType)
	if err != nil {
		return 0, err
	}
	mediaURL, err := directMediaURL(directPath, encFileHash, mt)
	if err != nil {
		return 0, err
	}
	maxSize = mediaDownloadMax(maxSize)
	if err := checkMediaDownloadLength(fileLength, maxSize); err != nil {
		return 0, err
	}
	if err := fsutil.EnsureWritableDir(filepath.Dir(targetPath)); err != nil {
		return 0, fmt.Errorf("create output dir: %w", err)
	}

	tmpFile, err := os.CreateTemp(filepath.Dir(targetPath), ".wacli-download-*")
	if err != nil {
		return 0, fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmpFile.Name()
	success := false
	defer func() {
		_ = tmpFile.Close()
		if !success {
			_ = os.Remove(tmpName)
		}
	}()

	iv, cipherKey, macKey := directMediaKeys(mediaKey, mt)
	encSize, encSum, mac, macTag, err := downloadDirectEncrypted(ctx, mediaURL, tmpFile, iv, macKey, maxSize+maxEncryptedMediaDownloadOverhead)
	if errors.Is(err, errDirectBodyTooLarge) {
		return 0, mediaTooLargeStreaming(maxSize)
	}
	if err != nil {
		return 0, err
	}
	if encSize <= mediaHMACLength {
		return 0, whatsmeow.ErrTooShortFile
	}
	if len(encFileHash) == sha256.Size && !hmac.Equal(encSum, encFileHash) {
		return 0, whatsmeow.ErrInvalidMediaEncSHA256
	}
	if !hmac.Equal(mac[:mediaHMACLength], macTag) {
		return 0, whatsmeow.ErrInvalidMediaHMAC
	}
	n, plainSum, err := decryptDirectMediaInPlace(ctx, tmpFile, encSize-mediaHMACLength, cipherKey, iv)
	if err != nil {
		return 0, err
	}
	if n > maxSize {
		return 0, mediaTooLarge(n, maxSize)
	}
	if fileLength > 0 && uint64(n) != fileLength {
		return 0, fmt.Errorf("%w: expected %d, got %d", whatsmeow.ErrFileLengthMismatch, fileLength, n)
	}
	if len(fileHash) == sha256.Size && !hmac.Equal(plainSum, fileHash) {
		return 0, whatsmeow.ErrInvalidMediaSHA256
	}
	// Cut the final padding and the trailing MAC: the plaintext is a prefix.
	if err := tmpFile.Truncate(n); err != nil {
		return 0, fmt.Errorf("truncate temp file: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		return 0, fmt.Errorf("flush temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return 0, fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		return 0, fmt.Errorf("move media file: %w", err)
	}
	success = true
	return n, nil
}

func directMediaURL(directPath string, encFileHash []byte, mediaType whatsmeow.MediaType) (string, error) {
	path := strings.TrimSpace(directPath)
	if strings.Contains(path, "://") || strings.HasPrefix(path, "//") {
		return "", fmt.Errorf("media download path must be a WhatsApp direct path, not a URL")
	}
	if !strings.HasPrefix(path, "/") {
		return "", fmt.Errorf("media download path does not start with slash: %s", path)
	}
	mediaURL := strings.TrimRight(directMediaBaseURL, "/") + path
	if len(encFileHash) > 0 {
		mediaURL = appendDirectMediaQuery(mediaURL, "hash", base64.URLEncoding.EncodeToString(encFileHash))
	}
	if mmsType := directMediaMMSType(mediaType); mmsType != "" {
		mediaURL = appendDirectMediaQuery(mediaURL, "mms-type", mmsType)
	}
	return appendDirectMediaQuery(mediaURL, "__wa-mms", ""), nil
}

func appendDirectMediaQuery(mediaURL, key, value string) string {
	sep := "?"
	if strings.Contains(mediaURL, "?") {
		sep = "&"
	}
	if strings.HasSuffix(mediaURL, "?") || strings.HasSuffix(mediaURL, "&") {
		sep = ""
	}
	return mediaURL + sep + key + "=" + value
}

func directMediaMMSType(mediaType whatsmeow.MediaType) string {
	switch mediaType {
	case whatsmeow.MediaImage:
		return "image"
	case whatsmeow.MediaAudio:
		return "audio"
	case whatsmeow.MediaVideo:
		return "video"
	case whatsmeow.MediaDocument:
		return "document"
	default:
		return ""
	}
}

// errDirectBodyTooLarge reports an encrypted body longer than maxBody.
var errDirectBodyTooLarge = errors.New("encrypted media body exceeds the download cap")

// downloadDirectEncrypted is pass one: the HTTP body goes to dst in chunks.
// The same pass hashes everything (the ciphertext digest covers the MAC) and
// feeds iv+ciphertext to the HMAC, holding back the trailing MAC bytes.
func downloadDirectEncrypted(ctx context.Context, mediaURL string, dst io.Writer, iv, macKey []byte, maxBody int64) (size int64, encSum, mac, macTag []byte, err error) {
	reqCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, mediaURL, nil)
	if err != nil {
		return 0, nil, nil, nil, fmt.Errorf("prepare media request: %w", err)
	}
	req.Header.Set("Origin", socket.Origin)
	req.Header.Set("Referer", socket.Origin+"/")
	resp, err := directMediaHTTPClient.Do(req)
	if err != nil {
		return 0, nil, nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, nil, nil, nil, whatsmeow.DownloadHTTPError{Response: resp}
	}
	if resp.ContentLength > maxBody {
		return 0, nil, nil, nil, errDirectBodyTooLarge
	}

	body := &stallWatchReader{r: resp.Body, timeout: directMediaStallTimeout, cancel: cancel}
	body.start()
	defer body.stop()

	encHash := sha256.New()
	macHash := hmac.New(sha256.New, macKey)
	macHash.Write(iv)
	tail := &macTailWriter{h: macHash}
	// Read one byte past the cap so an oversized body is detected, not truncated.
	size, err = io.CopyBuffer(io.MultiWriter(dst, encHash, tail), io.LimitReader(body, maxBody+1), make([]byte, directMediaChunk))
	if stalled := (*MediaDownloadStalledError)(nil); errors.As(context.Cause(reqCtx), &stalled) {
		return size, nil, nil, nil, stalled
	}
	if err != nil {
		return size, nil, nil, nil, err
	}
	if size > maxBody {
		return size, nil, nil, nil, errDirectBodyTooLarge
	}
	return size, encHash.Sum(nil), macHash.Sum(nil), tail.tag(), nil
}

// stallWatchReader cancels the request when no byte arrives for timeout.
type stallWatchReader struct {
	r        io.Reader
	timeout  time.Duration
	cancel   context.CancelCauseFunc
	received atomic.Int64
	timer    *time.Timer
}

func (s *stallWatchReader) start() {
	s.timer = time.AfterFunc(s.timeout, func() {
		s.cancel(&MediaDownloadStalledError{After: s.timeout, Bytes: s.received.Load()})
	})
}

func (s *stallWatchReader) stop() { s.timer.Stop() }

func (s *stallWatchReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if n > 0 {
		s.received.Add(int64(n))
		s.timer.Reset(s.timeout)
	}
	return n, err
}

// macTailWriter feeds the HMAC every byte except the last mediaHMACLength,
// which it keeps as the received MAC tag.
type macTailWriter struct {
	h    hash.Hash
	hold [mediaHMACLength]byte
	held int
}

func (m *macTailWriter) Write(p []byte) (int, error) {
	n := len(p)
	if n >= mediaHMACLength {
		m.h.Write(m.hold[:m.held])
		m.h.Write(p[:n-mediaHMACLength])
		m.held = copy(m.hold[:], p[n-mediaHMACLength:])
		return n, nil
	}
	// A short write: push out what no longer fits in the held tail.
	if over := m.held + n - mediaHMACLength; over > 0 {
		m.h.Write(m.hold[:over])
		m.held = copy(m.hold[:], m.hold[over:m.held])
	}
	m.held += copy(m.hold[m.held:], p)
	return n, nil
}

func (m *macTailWriter) tag() []byte { return append([]byte(nil), m.hold[:m.held]...) }

// decryptDirectMediaInPlace is pass two: AES-CBC over the first cipherLen bytes
// of f, chunk by chunk, writing each plaintext chunk back at the offset it was
// read from. The CBC decrypter carries the previous ciphertext block across
// calls, so reading a chunk before overwriting it is all the chaining needs.
// PKCS7 padding is checked on the final block only; the caller truncates f to
// the returned plaintext length, which also drops the trailing MAC.
func decryptDirectMediaInPlace(ctx context.Context, f *os.File, cipherLen int64, cipherKey, iv []byte) (int64, []byte, error) {
	if cipherLen <= 0 || cipherLen%aes.BlockSize != 0 {
		return 0, nil, fmt.Errorf("failed to decrypt file: ciphertext isn't a multiple of block size: %d / %d", cipherLen, aes.BlockSize)
	}
	block, err := aes.NewCipher(cipherKey)
	if err != nil {
		return 0, nil, fmt.Errorf("failed to decrypt file: %w", err)
	}
	cbc := cipher.NewCBCDecrypter(block, iv)
	plainHash := sha256.New()
	buf := make([]byte, directMediaChunk)
	// The last plaintext block is hashed only once padding is known.
	var last [aes.BlockSize]byte
	haveLast := false
	for off := int64(0); off < cipherLen; {
		if err := ctx.Err(); err != nil {
			return 0, nil, err
		}
		chunk := buf[:min(int64(len(buf)), cipherLen-off)]
		if _, err := f.ReadAt(chunk, off); err != nil {
			return 0, nil, fmt.Errorf("failed to decrypt file: %w", err)
		}
		cbc.CryptBlocks(chunk, chunk)
		if _, err := f.WriteAt(chunk, off); err != nil {
			return 0, nil, fmt.Errorf("write media file: %w", err)
		}
		if haveLast {
			plainHash.Write(last[:])
		}
		plainHash.Write(chunk[:len(chunk)-aes.BlockSize])
		copy(last[:], chunk[len(chunk)-aes.BlockSize:])
		haveLast = true
		off += int64(len(chunk))
	}
	padLen := int(last[aes.BlockSize-1])
	if padLen > aes.BlockSize {
		return 0, nil, fmt.Errorf("failed to decrypt file: padding is greater then the length: %d / %d", padLen, aes.BlockSize)
	}
	plainHash.Write(last[:aes.BlockSize-padLen])
	return cipherLen - int64(padLen), plainHash.Sum(nil), nil
}

func directMediaKeys(mediaKey []byte, appInfo whatsmeow.MediaType) (iv, cipherKey, macKey []byte) {
	expanded := hkdfutil.SHA256(mediaKey, nil, []byte(appInfo), 112)
	return expanded[:16], expanded[16:48], expanded[48:80]
}

const mediaHMACLength = 10

type limitedDownloadFile struct {
	*os.File
	max     int64
	userMax int64
	written int64
}

func (f *limitedDownloadFile) Write(p []byte) (int, error) {
	off, err := f.File.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	if off+int64(len(p)) > f.max {
		return 0, f.limitError()
	}
	n, err := f.File.Write(p)
	f.noteWritten(off + int64(n))
	return n, err
}

func (f *limitedDownloadFile) WriteAt(p []byte, off int64) (int, error) {
	if off+int64(len(p)) > f.max {
		return 0, f.limitError()
	}
	n, err := f.File.WriteAt(p, off)
	f.noteWritten(off + int64(n))
	return n, err
}

func (f *limitedDownloadFile) ReadFrom(r io.Reader) (int64, error) {
	off, err := f.File.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	remaining := max(f.max-off, 0)
	n, err := io.Copy(f.File, io.LimitReader(r, remaining))
	f.noteWritten(off + n)
	if err != nil {
		return n, err
	}
	var probe [1]byte
	extra, err := r.Read(probe[:])
	if extra > 0 {
		return n, f.limitError()
	}
	if err != nil && err != io.EOF {
		return n, err
	}
	return n, nil
}

func (f *limitedDownloadFile) Truncate(size int64) error {
	if size > f.max {
		return f.limitError()
	}
	if err := f.File.Truncate(size); err != nil {
		return err
	}
	if f.written > size {
		f.written = size
	}
	return nil
}

func (f *limitedDownloadFile) limitError() error {
	max := f.userMax
	if max <= 0 {
		max = f.max
	}
	return mediaTooLargeStreaming(max)
}

func (f *limitedDownloadFile) noteWritten(end int64) {
	if end > f.written {
		f.written = end
	}
}

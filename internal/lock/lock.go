package lock

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/fsutil"
)

type Lock struct {
	f *os.File
}

var ErrLocked = errors.New("store locked")

func Acquire(storeDir string) (*Lock, error) {
	if err := fsutil.EnsurePrivateDir(storeDir); err != nil {
		return nil, fmt.Errorf("create store dir: %w", err)
	}
	path := filepath.Join(storeDir, "LOCK")
	if err := fsutil.RestrictFile(path); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("set lock permissions: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}

	if err := lockFile(f); err != nil {
		info := ownerInfo(path)
		_ = f.Close()
		if !isLockContention(err) {
			return nil, fmt.Errorf("lock file: %w", err)
		}
		if info != "" {
			return nil, fmt.Errorf("store is locked (another wacli is running?): %w: %w (%s)", ErrLocked, err, info)
		}
		return nil, fmt.Errorf("store is locked (another wacli is running?): %w: %w", ErrLocked, err)
	}

	_ = f.Truncate(0)
	_, _ = fmt.Fprintf(f, "pid=%d\nacquired_at=%s\n", os.Getpid(), time.Now().Format(time.RFC3339Nano))
	_ = f.Sync()

	return &Lock{f: f}, nil
}

// Lock ownership comes from the OS. The file contents are best-effort diagnostics.
func ownerInfo(path string) string {
	b, _ := os.ReadFile(path)
	return strings.TrimSpace(string(b))
}

func AcquireWithTimeout(ctx context.Context, storeDir string, wait time.Duration) (*Lock, error) {
	return AcquireUnless(ctx, storeDir, wait, nil)
}

// AcquireUnless is AcquireWithTimeout for callers that can finish without the
// lock. It calls handled after each failed attempt during the wait, and stops
// waiting with the lock error once handled returns true.
func AcquireUnless(ctx context.Context, storeDir string, wait time.Duration, handled func(context.Context, error) bool) (*Lock, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if wait <= 0 {
		return Acquire(storeDir)
	}
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	var lastErr error
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if lastErr != nil && waitCtx.Err() != nil {
			return nil, fmt.Errorf("timed out waiting for store lock after %s: %w", wait, lastErr)
		}
		lk, err := Acquire(storeDir)
		if err == nil {
			return lk, nil
		}
		if !IsLocked(err) {
			return nil, err
		}
		lastErr = err
		if handled != nil && handled(waitCtx, err) {
			return nil, err
		}
		select {
		case <-waitCtx.Done():
		case <-ticker.C:
		}
	}
}

func IsLocked(err error) bool {
	return errors.Is(err, ErrLocked)
}

func Probe(storeDir string) (bool, string, error) {
	path := filepath.Join(storeDir, "LOCK")
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return false, "", nil
		}
		if !errors.Is(err, os.ErrPermission) {
			return false, "", fmt.Errorf("open lock file: %w", err)
		}
		f, err = os.OpenFile(path, os.O_RDONLY, 0)
		if err != nil {
			return false, "", fmt.Errorf("open lock file: %w", err)
		}
	}
	defer f.Close()

	if err := lockFile(f); err != nil {
		if !isLockContention(err) {
			return false, "", fmt.Errorf("lock file: %w", err)
		}
		return true, ownerInfo(path), nil
	}
	_ = unlockFile(f)
	return false, "", nil
}

func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	_ = unlockFile(l.f)
	err := l.f.Close()
	l.f = nil
	return err
}

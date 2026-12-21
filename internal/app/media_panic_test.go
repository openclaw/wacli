package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type panicFirstWA struct {
	*fakeWA
	attempts atomic.Int32
}

func (p *panicFirstWA) DownloadMediaToFile(ctx context.Context, directPath string, encFileHash, fileHash, mediaKey []byte, fileLength uint64, mediaType, mmsType string, targetPath string, maxSize int64) (int64, error) {
	if p.attempts.Add(1) == 1 {
		panic("simulated bad media payload")
	}
	return p.fakeWA.DownloadMediaToFile(ctx, directPath, encFileHash, fileHash, mediaKey, fileLength, mediaType, mmsType, targetPath, maxSize)
}

func TestMediaWorkerSurvivesPanic(t *testing.T) {
	for _, mode := range []string{"sync", "backfill"} {
		t.Run(mode, func(t *testing.T) {
			a := newTestApp(t)
			pf := &panicFirstWA{fakeWA: newFakeWA()}
			a.wa = pf
			chat := "123@s.whatsapp.net"
			now := time.Now()
			if err := a.db.UpsertChat(chat, "dm", "Alice", now); err != nil {
				t.Fatal(err)
			}
			// Backfill selects newest first.
			insertMediaMessage(t, a, chat, "boom", now)
			insertMediaMessage(t, a, chat, "ok", now.Add(-time.Second))
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if mode == "backfill" {
				got, err := a.BackfillMedia(ctx, BackfillMediaOptions{Workers: 1})
				want := BackfillMediaResult{Pending: 2, Attempted: 2, Failed: 1, Downloaded: 1}
				if err != nil || got != want {
					t.Fatalf("backfill=%+v, err=%v, want %+v", got, err, want)
				}
			} else {
				queue := newMediaQueue(2)
				wait, stop, err := a.runMediaWorkers(ctx, queue, 1)
				if err != nil {
					t.Fatal(err)
				}
				defer wait()
				defer stop()
				for _, id := range []string{"boom", "ok"} {
					queue.enqueue(ctx, mediaJob{chatJID: chat, msgID: id})
				}
				if !queue.waitIdle(ctx) {
					t.Fatal("media queue did not drain")
				}
			}
			if pf.attempts.Load() != 2 {
				t.Fatalf("download attempts = %d, want 2", pf.attempts.Load())
			}
			info, err := a.db.GetMediaDownloadInfo(chat, "ok")
			if err != nil || info.LocalPath == "" {
				t.Fatalf("second download missing after panic: path=%q, err=%v", info.LocalPath, err)
			}
		})
	}
}

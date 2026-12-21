package app

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/openclaw/wacli/internal/store"
)

type BackfillMediaOptions struct {
	ChatJID string
	Limit   int // Zero selects all pending downloads.
	Workers int // Zero starts up to four workers.
}

type BackfillMediaResult struct {
	Pending    int // Before applying Limit.
	Attempted  int
	Downloaded int
	Skipped    int
	Failed     int
}

// BackfillMedia fetches pending rows using the caller's authenticated connection.
func (a *App) BackfillMedia(ctx context.Context, opts BackfillMediaOptions) (BackfillMediaResult, error) {
	if err := ctx.Err(); err != nil {
		return BackfillMediaResult{}, err
	}
	if opts.Limit < 0 {
		return BackfillMediaResult{}, fmt.Errorf("limit must be >= 0")
	}
	if opts.Workers < 0 {
		return BackfillMediaResult{}, fmt.Errorf("workers must be >= 0")
	}
	opts.ChatJID = strings.TrimSpace(opts.ChatJID)

	workers := opts.Workers
	if workers <= 0 {
		workers = 4
	}

	pendingTotal, err := a.db.CountPendingMediaDownloads(ctx, opts.ChatJID)
	if err != nil {
		return BackfillMediaResult{}, fmt.Errorf("count pending media: %w", err)
	}
	result := BackfillMediaResult{Pending: pendingTotal}
	if pendingTotal == 0 {
		return result, ctx.Err()
	}

	jobs, err := a.db.ListPendingMediaDownloads(ctx, opts.ChatJID, "", opts.Limit)
	if err != nil {
		return result, fmt.Errorf("list pending media: %w", err)
	}
	if len(jobs) == 0 {
		return result, ctx.Err()
	}

	a.emitEvent("media_backfill_start", map[string]any{
		"pending":  pendingTotal,
		"selected": len(jobs),
		"chat_jid": opts.ChatJID,
	})

	var downloaded, skipped, failed atomic.Int64
	jobCh := make(chan store.PendingMediaDownload)
	var wg sync.WaitGroup
	for range min(workers, len(jobs)) {
		wg.Go(func() {
			for pj := range jobCh {
				if ctx.Err() != nil {
					return
				}
				switch a.runMediaJob(ctx, mediaJob{chatJID: pj.ChatJID, msgID: pj.MsgID}) {
				case mediaFailed:
					failed.Add(1)
				case mediaDownloaded:
					downloaded.Add(1)
				case mediaSkipped:
					skipped.Add(1)
				}
			}
		})
	}

feed:
	for _, job := range jobs {
		if ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
			break feed
		case jobCh <- job:
		}
	}
	close(jobCh)
	wg.Wait()

	result.Downloaded = int(downloaded.Load())
	result.Skipped = int(skipped.Load())
	result.Failed = int(failed.Load())
	result.Attempted = result.Downloaded + result.Skipped + result.Failed

	a.emitEvent("media_backfill_done", map[string]any{
		"pending":    result.Pending,
		"attempted":  result.Attempted,
		"downloaded": result.Downloaded,
		"skipped":    result.Skipped,
		"failed":     result.Failed,
	})

	return result, ctx.Err()
}

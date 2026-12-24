package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/types"
)

func TestDeleteForMeLockedStore(t *testing.T) {
	dir := newLockedDeleteStore(t)
	db := openDeleteStore(t, dir)
	rec := &revokeRecorder{}
	d := testDelegatedDelete(dir, db, deletePairAlias(delPN, delLID), rec)
	var requests atomic.Int32
	var patches atomic.Int32
	d.forMe = func(_ context.Context, recheck func() (store.Message, types.MessageInfo, error)) (error, error) {
		msg, info, err := recheck()
		if err != nil {
			return nil, err
		}
		if !info.IsFromMe || info.Chat.String() != delLID || info.ID != delID || !info.Timestamp.Equal(msg.Timestamp) {
			return nil, errors.New("wrong patch target")
		}
		patches.Add(1)
		return db.MarkBoundMessageDeletedForMe(msg), nil
	}
	stop, err := startSendDelegateServerForStore(t.Context(), dir, sendSpacing{}, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
		requests.Add(1)
		if req.Kind != "delete_for_me_bound" || req.TargetChat != delLID || req.ID != delID || req.ForMe == nil || req.PostSendWaitMS != 0 {
			t.Errorf("wrong target %s %s %s", req.Kind, req.TargetChat, req.ID)
		}
		return executeDelegatedDeleteForMe(ctx, d, req)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	args := []string{"--store", dir, "--json", "--lock-wait", "2s", "--timeout", "3s", "messages", "delete", "--chat", delPN, "--id", delID, "--for-me", "--post-send-wait", "1m"}
	stdout, stderr, err := runPresenceDelegateHelper(t, args)
	if err != nil || requests.Load() != 1 || patches.Load() != 1 || !strings.Contains(stdout, `"deleted_for_me":true`) || !strings.Contains(stdout, `"delegated":true`) || !strings.Contains(stdout, `"deleted_media":false`) || strings.Contains(stdout, "revoked") {
		t.Fatalf("requests=%d err=%v stdout=%q stderr=%q", requests.Load(), err, stdout, stderr)
	}
	msg, err := db.GetMessage(delLID, delID)
	if err != nil || !msg.DeletedForMe || msg.Revoked || msg.Text != "fixture" || msg.DeletedAt == nil || msg.DeletionReason != store.MessageDeletionReasonWhatsAppDeleteForMe {
		t.Fatalf("wrong tombstone: %+v err=%v", msg, err)
	}
	if _, _, err := runPresenceDelegateHelper(t, args); err == nil || requests.Load() != 1 || patches.Load() != 1 || len(rec.calledWith()) != 0 {
		t.Fatalf("duplicate err=%v requests=%d patches=%d revokes=%v", err, requests.Load(), patches.Load(), rec.calledWith())
	}
}

func TestDeleteForMeRechecksAfterQueue(t *testing.T) {
	for _, change := range []string{"unchanged", "sender", "direction", "timestamp", "row", "tombstone", "alias", "ambiguous", "offline", "missing binding", "override"} {
		t.Run(change, func(t *testing.T) {
			dir := newLockedDeleteStore(t)
			db := openDeleteStore(t, dir)
			chat := delGroup
			if change == "alias" || change == "ambiguous" {
				chat = delPN
			} else {
				putDeleteRow(t, db, chat, delID, fromSomeoneElse)
			}
			req, err := bindDelegatedDelete(t.Context(), &rootFlags{storeDir: dir}, chat, delID, "", true)
			if err != nil {
				t.Fatal(err)
			}
			rec := &revokeRecorder{}
			d := testDelegatedDelete(dir, db, deletePairAlias(delPN, delLID), rec)
			calls := 0
			switch change {
			case "missing binding":
				req.ForMe = nil
			case "override":
				req.Sender = delOther
			case "offline":
				d.connected = func() bool { return false }
			case "alias":
				d.alias = deleteNoAlias
			}
			d.forMe = func(_ context.Context, recheck func() (store.Message, types.MessageInfo, error)) (error, error) {
				switch change {
				case "sender", "direction", "timestamp":
					putDeleteRow(t, db, chat, delID, func(p *store.UpsertMessageParams) {
						fromSomeoneElse(p)
						switch change {
						case "sender":
							p.SenderJID = delOther
						case "direction":
							p.FromMe = true
						case "timestamp":
							p.Timestamp = p.Timestamp.Add(time.Second)
							p.Text = "different"
						}
					})
				case "row":
					if err := db.DeleteChat(chat); err != nil {
						t.Fatal(err)
					}
					putDeleteRow(t, db, chat, delID, fromSomeoneElse)
				case "tombstone":
					if err := db.MarkMessageRevoked(chat, delID); err != nil {
						t.Fatal(err)
					}
				case "ambiguous":
					putDeleteRow(t, db, delPN, delID, nil)
				}
				msg, info, err := recheck()
				if err != nil {
					return nil, err
				}
				calls++
				if info.IsFromMe || !info.IsGroup || info.Sender.String() != delPN || info.Chat.String() != delGroup || info.ID != delID {
					t.Errorf("wrong patch info: %+v", info)
				}
				return db.MarkBoundMessageDeletedForMe(msg), nil
			}
			resp, err := executeDelegatedDeleteForMe(t.Context(), d, req)
			if change == "unchanged" {
				if err != nil || !resp.DeletedForMe || resp.StoreWarning != "" || calls != 1 {
					t.Fatalf("resp=%+v err=%v calls=%d", resp, err, calls)
				}
			} else if err == nil || calls != 0 || resp.DeletedForMe {
				t.Fatalf("err=%v calls=%d", err, calls)
			}
			if len(rec.calledWith()) != 0 {
				t.Fatal("called revoke")
			}
		})
	}
}

func TestDeleteForMeRefusalAndUncertainReply(t *testing.T) {
	for _, mode := range []string{"old sync", "wrong target", "revoke reply", "accepted with warning", "empty reply"} {
		t.Run(mode, func(t *testing.T) {
			dir := newLockedDeleteStore(t)
			var count atomic.Int32
			stop, err := startSendDelegateServerForStore(t.Context(), dir, sendSpacing{}, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
				count.Add(1)
				if req.Kind != deleteForMeKind {
					return sendDelegateResponse{}, errors.New("unexpected kind")
				}
				resp := sendDelegateResponse{OK: true, DeletedForMe: true, Target: req.ID, To: req.TargetChat}
				switch mode {
				case "old sync":
					return sendDelegateResponse{}, fmt.Errorf("unsupported send kind %q", req.Kind)
				case "wrong target":
					resp.Target = delNext
				case "revoke reply":
					resp.Sent, resp.DeletedForMe, resp.ID = true, false, "wrong"
				case "accepted with warning":
					resp.StoreWarning = "local write failed"
				case "empty reply":
					resp = sendDelegateResponse{}
				}
				return resp, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
			stdout, stderr, err := runPresenceDelegateHelper(t, []string{"--store", dir, "--json", "--lock-wait", "1s", "messages", "delete", "--chat", delPN, "--id", delID, "--for-me"})
			if count.Load() != 1 {
				t.Fatalf("requests=%d", count.Load())
			}
			switch mode {
			case "old sync":
				if err == nil || !strings.Contains(stderr, "Nothing was deleted") || !strings.Contains(stderr, "restart sync") {
					t.Fatalf("err=%v stderr=%q", err, stderr)
				}
			case "accepted with warning":
				if err != nil || !strings.Contains(stdout, `"store_warning":"local write failed"`) || !strings.Contains(stderr, "do not retry") {
					t.Fatalf("err=%v stdout=%q stderr=%q", err, stdout, stderr)
				}
			default:
				if err == nil || !strings.Contains(stderr, "delete outcome unknown") || strings.Contains(stderr, "for everyone") {
					t.Fatalf("err=%v stderr=%q", err, stderr)
				}
			}
		})
	}
}

func TestDeleteForMeRefusesEditBeforeOriginal(t *testing.T) {
	dir := newLockedDeleteStore(t)
	db := openDeleteStore(t, dir)
	putDeleteRow(t, db, delGroup, delID, func(p *store.UpsertMessageParams) { p.Edited = true })
	_, err := bindDelegatedDelete(t.Context(), &rootFlags{storeDir: dir}, delGroup, delID, "", true)
	if err == nil || !strings.Contains(err.Error(), "original timestamp") {
		t.Fatalf("bound an edit time: %v", err)
	}
}

func TestDeleteForMeRefusesConflictingKind(t *testing.T) {
	for _, req := range []sendDelegateRequest{
		{Kind: deleteKind, ForMe: &store.DeleteForMeIdentity{RowID: 1}},
		{Kind: deleteForMeKind},
	} {
		req.Version = sendDelegateVersion
		if _, err := executeDelegatedSend(t.Context(), nil, req); err == nil || !strings.Contains(err.Error(), "nothing was deleted") {
			t.Fatalf("err=%v", err)
		}
	}
}

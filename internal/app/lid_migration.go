package app

import (
	"context"
	"fmt"
	"os"
	"strings"

	"go.mau.fi/whatsmeow/types"
)

func (a *App) verifyPrivateAlias(ctx context.Context, phone types.JID, author string) (bool, error) {
	if phone.Server == types.HiddenUserServer {
		return phone.ToNonAD().String() == author, nil
	}
	if phone.Server != types.DefaultUserServer {
		return false, nil
	}
	if !a.wa.IsConnected() {
		return false, fmt.Errorf("cannot verify private reply alias while disconnected")
	}
	phone = phone.ToNonAD()
	info, err := a.wa.GetUserInfo(ctx, []types.JID{phone})
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		return false, err
	}
	return info[phone].LID.ToNonAD().String() == author, nil
}

func (a *App) migrateHistoricalLIDs(ctx context.Context) error {
	if a == nil || a.db == nil || a.wa == nil {
		return nil
	}
	lids, err := a.db.HistoricalLIDJIDs()
	if err != nil {
		return fmt.Errorf("load historical LID rows: %w", err)
	}
	for _, raw := range lids {
		if err := ctx.Err(); err != nil {
			return err
		}
		lid, err := types.ParseJID(strings.TrimSpace(raw))
		if err != nil || lid.Server != types.HiddenUserServer {
			continue
		}
		pn := a.wa.ResolveLIDToPN(ctx, lid)
		if err := ctx.Err(); err != nil {
			return err
		}
		if pn.IsEmpty() || pn.Server != types.DefaultUserServer {
			continue
		}
		// A stale reverse mapping must not move a private group quote into
		// the new owner's chat. Offline commands defer this repair to sync.
		private, err := a.db.HasPrivateReplyAuthor(raw)
		if err != nil {
			return err
		}
		if private {
			if !a.wa.IsConnected() {
				continue
			}
			verified, err := a.verifyPrivateAlias(ctx, pn, lid.ToNonAD().String())
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// Offline repair can wait. Unlike an incoming snapshot, no
			// acknowledgement depends on this migration.
			if err != nil || !verified {
				continue
			}
		}
		pnJID := canonicalJIDString(pn)
		pendingMedia, err := a.db.LIDMigrationPurgedMedia(raw, pnJID)
		if err != nil {
			return fmt.Errorf("load purged alias media for historical LID %s: %w", raw, err)
		}
		for start := 0; start < len(pendingMedia); {
			end := start + 1
			for end < len(pendingMedia) && pendingMedia[end].ChatJID == pendingMedia[start].ChatJID && pendingMedia[end].MsgID == pendingMedia[start].MsgID {
				end++
			}
			for _, media := range pendingMedia[start:end] {
				if err := os.Remove(media.LocalPath); err != nil && !os.IsNotExist(err) {
					return fmt.Errorf("remove purged alias media for historical LID %s: %w", raw, err)
				}
			}
			media := pendingMedia[start]
			if err := a.db.ClearMessageLocalMedia(media.ChatJID, media.MsgID); err != nil {
				return fmt.Errorf("clear purged alias media for historical LID %s: %w", raw, err)
			}
			start = end
		}
		if err := a.db.MigrateLIDToPN(raw, pnJID); err != nil {
			return fmt.Errorf("migrate historical LID %s: %w", raw, err)
		}
	}
	return nil
}

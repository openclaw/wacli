package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

const sendStickerMIME = "image/webp"

const (
	stickerDimension       = 512
	maxStaticStickerBytes  = 100 * 1024
	maxAnimatedStickerByte = 500 * 1024
)

type sendStickerOptions struct {
	replyTo       string
	replyToSender string
}

type webPStickerMetadata struct {
	width    uint32
	height   uint32
	animated bool
}

func sendSticker(ctx context.Context, a sendApp, to types.JID, filePath string, opts sendStickerOptions) (sendFileOutcome, error) {
	data, err := readSendFileData(filePath)
	if err != nil {
		return sendFileOutcome{}, err
	}
	meta, err := validateWebPSticker(data)
	if err != nil {
		return sendFileOutcome{}, err
	}

	// Quote before uploading, as file sends do.
	replyContext, err := buildReplyContextInfo(ctx, a.WA(), a.DB(), to, opts.replyTo, opts.replyToSender)
	if err != nil {
		return sendFileOutcome{}, err
	}
	uploadType, err := wa.MediaTypeFromString("sticker")
	if err != nil {
		return sendFileOutcome{}, err
	}
	up, err := a.WA().Upload(ctx, data, uploadType)
	if err != nil {
		return sendFileOutcome{}, err
	}
	msg := newStickerMessage(up, replyContext, meta)

	id, err := a.WA().SendProtoMessage(ctx, to, msg)
	if err != nil {
		return sendFileOutcome{}, err
	}

	now := time.Now().UTC()
	name := filepath.Base(filePath)
	// Keep the exact address returned by send for downloads, replies and context.
	phone := canonicalOutboundChat(ctx, a.WA(), to)
	chatName, contact := outboundStickerName(ctx, a, to, phone)
	var storeErr error
	if err := a.DB().UpsertChat(to.String(), chatKindFromJID(to), chatName, now); err != nil {
		storeErr = fmt.Errorf("chat update: %w", err)
	}
	// Startup reconciliation keeps a nonempty phone-row name. Refresh only
	// an existing row, and only from a current contact, never a saved fallback.
	if contact && to.Server == types.HiddenUserServer && phone.Server == types.DefaultUserServer {
		if err := a.DB().UpdateExistingChatName(phone.String(), chatName); err != nil {
			storeErr = errors.Join(storeErr, fmt.Errorf("contact name update: %w", err))
		}
	}
	if err := a.DB().UpsertMessage(store.UpsertMessageParams{
		ChatJID:         to.String(),
		ChatName:        chatName,
		MsgID:           id,
		SenderJID:       "",
		SenderName:      "me",
		Timestamp:       now,
		FromMe:          true,
		MediaType:       "sticker",
		Filename:        name,
		MimeType:        sendStickerMIME,
		DirectPath:      up.DirectPath,
		MediaKey:        up.MediaKey,
		FileSHA256:      up.FileSHA256,
		FileEncSHA256:   up.FileEncSHA256,
		FileLength:      up.FileLength,
		QuotedMsgID:     replyContext.GetStanzaID(),
		QuotedSenderJID: canonicalOutboundQuoteSender(ctx, a.WA(), replyContext.GetParticipant()),
	}); err != nil {
		storeErr = errors.Join(storeErr, fmt.Errorf("message update: %w", err))
	}

	return sendFileOutcome{
		id: id,
		meta: map[string]string{
			"name":      name,
			"mime_type": sendStickerMIME,
			"media":     "sticker",
		},
		storeWarning: storeErr,
	}, nil
}

func outboundStickerName(ctx context.Context, a sendApp, wire, phone types.JID) (string, bool) {
	if wire.Server != types.DefaultUserServer && wire.Server != types.HiddenUserServer {
		return a.WA().ResolveChatName(ctx, wire, ""), false
	}
	masked := ""
	var contacts []types.ContactInfo
	for _, jid := range []types.JID{phone, wire} {
		if info, err := a.WA().GetContact(ctx, jid.ToNonAD()); err == nil && info.Found {
			if masked == "" {
				masked = strings.TrimSpace(info.RedactedPhone)
			}
			info.RedactedPhone = ""
			contacts = append(contacts, info)
		}
		if phone == wire {
			break
		}
	}
	// A saved name under either address beats a profile name under the other.
	for _, profile := range []bool{false, true} {
		for _, info := range contacts {
			if !profile {
				info.PushName = ""
			}
			if name := wa.BestContactName(info); name != "" && name != phone.String() && name != wire.String() {
				return name, true
			}
		}
	}
	for _, key := range jidStrings([]types.JID{wire, phone}) {
		if stored, err := a.DB().GetChat(key); err == nil {
			if name := strings.TrimSpace(stored.Name); name != "" && name != wire.String() && name != phone.String() && name != masked {
				return name, false
			}
		}
	}
	if masked != "" {
		return masked, false
	}
	return wire.String(), false
}

func newStickerMessage(up whatsmeow.UploadResponse, info *waProto.ContextInfo, meta webPStickerMetadata) *waProto.Message {
	return &waProto.Message{
		StickerMessage: &waProto.StickerMessage{
			URL:           proto.String(up.URL),
			DirectPath:    proto.String(up.DirectPath),
			MediaKey:      up.MediaKey,
			FileEncSHA256: up.FileEncSHA256,
			FileSHA256:    up.FileSHA256,
			FileLength:    proto.Uint64(up.FileLength),
			Mimetype:      proto.String(sendStickerMIME),
			Height:        proto.Uint32(meta.height),
			Width:         proto.Uint32(meta.width),
			IsAnimated:    proto.Bool(meta.animated),
			ContextInfo:   info,
		},
	}
}

func validateWebPSticker(data []byte) (webPStickerMetadata, error) {
	meta, err := parseWebPStickerMetadata(data)
	if err != nil {
		return webPStickerMetadata{}, fmt.Errorf("stickers must be valid WebP files")
	}
	if meta.width != stickerDimension || meta.height != stickerDimension {
		return webPStickerMetadata{}, fmt.Errorf("stickers must be %dx%d WebP files (got %dx%d)", stickerDimension, stickerDimension, meta.width, meta.height)
	}
	maxBytes := maxStaticStickerBytes
	kind := "static"
	if meta.animated {
		maxBytes = maxAnimatedStickerByte
		kind = "animated"
	}
	if len(data) > maxBytes {
		return webPStickerMetadata{}, fmt.Errorf("%s stickers must be at most %d KiB (got %d KiB)", kind, maxBytes/1024, (len(data)+1023)/1024)
	}
	return meta, nil
}

func parseWebPStickerMetadata(data []byte) (webPStickerMetadata, error) {
	if len(data) < 12 || !bytes.Equal(data[0:4], []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("WEBP")) {
		return webPStickerMetadata{}, fmt.Errorf("missing WebP header")
	}
	for off := 12; off+8 <= len(data); {
		chunkType := string(data[off : off+4])
		chunkSize := int(binary.LittleEndian.Uint32(data[off+4 : off+8]))
		chunkStart := off + 8
		chunkEnd := chunkStart + chunkSize
		if chunkSize < 0 || chunkEnd > len(data) {
			return webPStickerMetadata{}, fmt.Errorf("invalid WebP chunk size")
		}
		chunk := data[chunkStart:chunkEnd]
		switch chunkType {
		case "VP8X":
			meta, err := parseWebPVP8X(chunk)
			if err != nil {
				return webPStickerMetadata{}, err
			}
			return meta, nil
		case "VP8L":
			meta, err := parseWebPVP8L(chunk)
			if err != nil {
				return webPStickerMetadata{}, err
			}
			return meta, nil
		case "VP8 ":
			meta, err := parseWebPVP8(chunk)
			if err != nil {
				return webPStickerMetadata{}, err
			}
			return meta, nil
		}
		off = chunkEnd
		if chunkSize%2 == 1 {
			off++
		}
	}
	return webPStickerMetadata{}, fmt.Errorf("missing WebP image chunk")
}

func parseWebPVP8X(chunk []byte) (webPStickerMetadata, error) {
	if len(chunk) < 10 {
		return webPStickerMetadata{}, fmt.Errorf("short VP8X chunk")
	}
	width := uint32(chunk[4]) | uint32(chunk[5])<<8 | uint32(chunk[6])<<16
	height := uint32(chunk[7]) | uint32(chunk[8])<<8 | uint32(chunk[9])<<16
	return webPStickerMetadata{
		width:    width + 1,
		height:   height + 1,
		animated: chunk[0]&0x02 != 0,
	}, nil
}

func parseWebPVP8L(chunk []byte) (webPStickerMetadata, error) {
	if len(chunk) < 5 || chunk[0] != 0x2f {
		return webPStickerMetadata{}, fmt.Errorf("invalid VP8L chunk")
	}
	bits := binary.LittleEndian.Uint32(chunk[1:5])
	return webPStickerMetadata{
		width:  (bits & 0x3fff) + 1,
		height: ((bits >> 14) & 0x3fff) + 1,
	}, nil
}

func parseWebPVP8(chunk []byte) (webPStickerMetadata, error) {
	if len(chunk) < 10 || !bytes.Equal(chunk[3:6], []byte{0x9d, 0x01, 0x2a}) {
		return webPStickerMetadata{}, fmt.Errorf("invalid VP8 chunk")
	}
	return webPStickerMetadata{
		width:  uint32(binary.LittleEndian.Uint16(chunk[6:8]) & 0x3fff),
		height: uint32(binary.LittleEndian.Uint16(chunk[8:10]) & 0x3fff),
	}, nil
}

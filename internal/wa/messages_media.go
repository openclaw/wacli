package wa

import (
	"strings"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waE2E"
)

type businessMediaHeader interface {
	GetDocumentMessage() *waProto.DocumentMessage
	GetImageMessage() *waProto.ImageMessage
	GetVideoMessage() *waProto.VideoMessage
}

func extractBusinessHeaderMedia(m *waProto.Message, pm *ParsedMessage) {
	if pm.Media != nil {
		return
	}
	tmpl := m.GetTemplateMessage()
	headers := []businessMediaHeader{
		hydratedTemplate(tmpl),
		tmpl.GetFourRowTemplate(),
		tmpl.GetInteractiveMessageTemplate().GetHeader(),
		m.GetButtonsMessage(),
		m.GetInteractiveMessage().GetHeader(),
	}
	for _, header := range headers {
		// Generated getters accept nil receivers. Reuse the ordinary media
		// mapper after business text so the header cannot replace that text.
		extractMedia(&waProto.Message{
			DocumentMessage: header.GetDocumentMessage(),
			ImageMessage:    header.GetImageMessage(),
			VideoMessage:    header.GetVideoMessage(),
		}, pm)
		if pm.Media != nil {
			return
		}
	}
}

type mediaSource interface {
	whatsmeow.DownloadableMessage
	GetMimetype() string
}

func messageMedia(source mediaSource, kind, caption string, length uint64) *Media {
	return &Media{
		Type:          kind,
		Caption:       caption,
		MimeType:      source.GetMimetype(),
		DirectPath:    source.GetDirectPath(),
		MediaKey:      clone(source.GetMediaKey()),
		FileSHA256:    clone(source.GetFileSHA256()),
		FileEncSHA256: clone(source.GetFileEncSHA256()),
		FileLength:    length,
	}
}

func extractMedia(m *waProto.Message, pm *ParsedMessage) {
	// A group history share carries a downloadable bundle and a separate notice.
	if b := m.GetMessageHistoryBundle(); b != nil {
		pm.Media = messageMedia(b, "group-history", "", 0)
	}
	if m.GetMessageHistoryNotice() != nil && pm.Text == "" {
		pm.Text = "[Group history notice]"
	}
	if img := m.GetImageMessage(); img != nil {
		if pm.Text == "" {
			pm.Text = img.GetCaption()
		}
		pm.Media = messageMedia(img, "image", img.GetCaption(), img.GetFileLength())
	}

	if vid := m.GetVideoMessage(); vid != nil {
		extractVideo(vid, pm)
	}
	// Round video notes (PTV) carry an ordinary VideoMessage in their own field.
	if ptv := m.GetPtvMessage(); ptv != nil {
		extractVideo(ptv, pm)
	}

	if aud := m.GetAudioMessage(); aud != nil {
		// Preserve supplied text before adding the display-only fallback.
		caption := pm.Text
		if pm.Text == "" {
			pm.Text = "[Audio]"
		}
		pm.Media = messageMedia(aud, "audio", caption, aud.GetFileLength())
	}

	if doc := m.GetDocumentMessage(); doc != nil {
		if pm.Text == "" {
			pm.Text = doc.GetCaption()
		}
		pm.Media = messageMedia(doc, "document", doc.GetCaption(), doc.GetFileLength())
		pm.Media.Filename = doc.GetFileName()
	}

	if sticker := m.GetStickerMessage(); sticker != nil {
		pm.Media = messageMedia(sticker, "sticker", "", sticker.GetFileLength())
	}
}

func extractVideo(vid *waProto.VideoMessage, pm *ParsedMessage) {
	if pm.Text == "" {
		pm.Text = vid.GetCaption()
	}
	mediaType := "video"
	if vid.GetGifPlayback() {
		mediaType = "gif"
	}
	pm.Media = messageMedia(vid, mediaType, vid.GetCaption(), vid.GetFileLength())
}

func extractLocation(m *waProto.Message, pm *ParsedMessage) {
	if loc := m.GetLocationMessage(); loc != nil {
		pm.Location = &Location{
			Latitude:  loc.GetDegreesLatitude(),
			Longitude: loc.GetDegreesLongitude(),
			Name:      strings.TrimSpace(loc.GetName()),
			Address:   strings.TrimSpace(loc.GetAddress()),
		}
		pm.Media = &Media{Type: "location", Caption: pm.Location.Name}
		return
	}
	if live := m.GetLiveLocationMessage(); live != nil {
		pm.Location = &Location{
			Latitude:  live.GetDegreesLatitude(),
			Longitude: live.GetDegreesLongitude(),
			Name:      strings.TrimSpace(live.GetCaption()),
			IsLive:    true,
		}
		pm.Media = &Media{Type: "live_location", Caption: pm.Location.Name}
	}
}

func extractHDParent(m *waProto.Message, pm *ParsedMessage) {
	a := m.GetMessageContextInfo().GetMessageAssociation()
	if a == nil || pm.Media == nil {
		return
	}
	parent := a.GetParentMessageKey()
	id := strings.TrimSpace(parent.GetID())
	if id == "" || id == pm.ID {
		return
	}
	switch a.GetAssociationType() {
	case waE2E.MessageAssociation_HD_IMAGE_DUAL_UPLOAD:
		if pm.Media.Type != "image" {
			return
		}
	case waE2E.MessageAssociation_HD_VIDEO_DUAL_UPLOAD:
		if pm.Media.Type != "video" && pm.Media.Type != "gif" {
			return
		}
	default:
		return
	}
	pm.HDParentKey = parent
	pm.ParentMsgID = id
	pm.AssociationType = a.GetAssociationType().String()
}

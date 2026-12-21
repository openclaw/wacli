package wa

import (
	"strings"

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

func extractMedia(m *waProto.Message, pm *ParsedMessage) {
	// A group history share carries a downloadable bundle and a separate notice.
	if b := m.GetMessageHistoryBundle(); b != nil {
		pm.Media = &Media{
			Type:          "group-history",
			MimeType:      b.GetMimetype(),
			DirectPath:    b.GetDirectPath(),
			MediaKey:      clone(b.GetMediaKey()),
			FileSHA256:    clone(b.GetFileSHA256()),
			FileEncSHA256: clone(b.GetFileEncSHA256()),
		}
	}
	if m.GetMessageHistoryNotice() != nil && pm.Text == "" {
		pm.Text = "[Group history notice]"
	}
	if img := m.GetImageMessage(); img != nil {
		if pm.Text == "" {
			pm.Text = img.GetCaption()
		}
		pm.Media = &Media{
			Type:          "image",
			Caption:       img.GetCaption(),
			MimeType:      img.GetMimetype(),
			DirectPath:    img.GetDirectPath(),
			MediaKey:      clone(img.GetMediaKey()),
			FileSHA256:    clone(img.GetFileSHA256()),
			FileEncSHA256: clone(img.GetFileEncSHA256()),
			FileLength:    img.GetFileLength(),
		}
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
		pm.Media = &Media{
			Type:          "audio",
			Caption:       caption,
			MimeType:      aud.GetMimetype(),
			DirectPath:    aud.GetDirectPath(),
			MediaKey:      clone(aud.GetMediaKey()),
			FileSHA256:    clone(aud.GetFileSHA256()),
			FileEncSHA256: clone(aud.GetFileEncSHA256()),
			FileLength:    aud.GetFileLength(),
		}
	}

	if doc := m.GetDocumentMessage(); doc != nil {
		if pm.Text == "" {
			pm.Text = doc.GetCaption()
		}
		pm.Media = &Media{
			Type:          "document",
			Caption:       doc.GetCaption(),
			Filename:      doc.GetFileName(),
			MimeType:      doc.GetMimetype(),
			DirectPath:    doc.GetDirectPath(),
			MediaKey:      clone(doc.GetMediaKey()),
			FileSHA256:    clone(doc.GetFileSHA256()),
			FileEncSHA256: clone(doc.GetFileEncSHA256()),
			FileLength:    doc.GetFileLength(),
		}
	}

	if sticker := m.GetStickerMessage(); sticker != nil {
		pm.Media = &Media{
			Type:          "sticker",
			MimeType:      sticker.GetMimetype(),
			DirectPath:    sticker.GetDirectPath(),
			MediaKey:      clone(sticker.GetMediaKey()),
			FileSHA256:    clone(sticker.GetFileSHA256()),
			FileEncSHA256: clone(sticker.GetFileEncSHA256()),
			FileLength:    sticker.GetFileLength(),
		}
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
	pm.Media = &Media{
		Type:          mediaType,
		Caption:       vid.GetCaption(),
		MimeType:      vid.GetMimetype(),
		DirectPath:    vid.GetDirectPath(),
		MediaKey:      clone(vid.GetMediaKey()),
		FileSHA256:    clone(vid.GetFileSHA256()),
		FileEncSHA256: clone(vid.GetFileEncSHA256()),
		FileLength:    vid.GetFileLength(),
	}
}

func extractLocation(m *waProto.Message, pm *ParsedMessage) {
	if loc := m.GetLocationMessage(); loc != nil {
		pm.Location = &Location{
			Latitude:  loc.GetDegreesLatitude(),
			Longitude: loc.GetDegreesLongitude(),
			Name:      strings.TrimSpace(loc.GetName()),
			Address:   strings.TrimSpace(loc.GetAddress()),
		}
		pm.Media = &Media{Type: "location", Caption: strings.TrimSpace(loc.GetName())}
		return
	}
	if live := m.GetLiveLocationMessage(); live != nil {
		pm.Location = &Location{
			Latitude:  live.GetDegreesLatitude(),
			Longitude: live.GetDegreesLongitude(),
			Name:      strings.TrimSpace(live.GetCaption()),
			IsLive:    true,
		}
		pm.Media = &Media{Type: "live_location", Caption: strings.TrimSpace(live.GetCaption())}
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

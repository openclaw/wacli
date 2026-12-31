package wa

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"go.mau.fi/whatsmeow/types/richresponse"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type Media struct {
	Type          string
	Caption       string
	Filename      string
	MimeType      string
	DirectPath    string
	MediaKey      []byte
	FileSHA256    []byte
	FileEncSHA256 []byte
	FileLength    uint64
}

type Location struct {
	Latitude  float64
	Longitude float64
	Name      string
	Address   string
	IsLive    bool
}

type Button struct {
	Type         string `json:"type"`
	DisplayText  string `json:"display_text"`
	ID           string `json:"id,omitempty"`
	URL          string `json:"url,omitempty"`
	PhoneNumber  string `json:"phone_number,omitempty"`
	Description  string `json:"description,omitempty"`
	ResponseType string `json:"response_type,omitempty"`
	Index        int    `json:"index,omitempty"`
}

// Poll captures the question + option list extracted from an incoming
// PollCreationMessage (any of V1/V2/V3/V4/V5/V6).
type Poll struct {
	Question        string
	Options         []string
	SelectableCount uint32
}

// PollVoteRef references the original poll a PollUpdateMessage is voting on.
// Decryption of the vote happens later in the sync handler.
type PollVoteRef struct {
	PollMessageID string
	PollChatJID   string
	PollSenderJID string
	SenderTsMS    int64
}

// PollAddOptionRef references an added option for an existing poll. Encrypted
// add-option messages initially carry only the poll key; the option is filled
// after decryption in the sync layer.
type PollAddOptionRef struct {
	PollMessageID string
	PollChatJID   string
	PollSenderJID string
	Option        string
}

type ParsedMessage struct {
	Housekeeping     bool                `json:"-"`
	HDParentKey      *waProto.MessageKey `json:"-"`
	ParentMsgID      string              `json:",omitempty"`
	AssociationType  string              `json:",omitempty"`
	MemberLabel      *waE2E.MemberLabel  `json:"-"`
	StatusBackground string              `json:"-"` // #AARRGGBB
	StatusFont       int32               `json:"-"`
	MentionedJIDs    []string
	Chat             types.JID
	ID               string
	SenderJID        string
	Timestamp        time.Time
	FromMe           bool
	Text             string
	Buttons          []Button
	Media            *Media
	Location         *Location
	Poll             *Poll
	PollVote         *PollVoteRef
	PollAdd          *PollAddOptionRef
	PushName         string
	ReplyToID        string
	ReplyToSenderJID string
	ReplyToDisplay   string
	ReactionToID     string
	ReactionEmoji    string
	IsForwarded      bool
	ForwardingScore  uint32
	StarredKnown     bool
	Starred          bool
	Edited           bool
	Revoked          bool
	Call             *ParsedCallEvent
	// UnhandledPayload names the populated waE2E.Message field when parsing
	// extracted no content at all. Empty when the message was understood.
	UnhandledPayload string
	// PartialPayload identifies an unsupported component alongside readable content.
	PartialPayload string
}

func ParseLiveMessage(evt *events.Message) ParsedMessage {
	msg := ParsedMessage{
		Chat: evt.Info.Chat,
		ID:   evt.Info.ID,
		// UTC, matching ParseHistoryMessage: this value is marshalled straight
		// into webhook payloads, where the host's zone would otherwise decide
		// the wire format. The instant is unchanged.
		Timestamp: evt.Info.Timestamp.UTC(),
		FromMe:    evt.Info.IsFromMe,
		PushName:  evt.Info.PushName,
	}
	if s := evt.Info.Sender.String(); s != "" {
		msg.SenderJID = s
	}
	if evt.Info.DeviceSentMeta != nil {
		applyDeviceSentDestination(evt.Info.DeviceSentMeta.DestinationJID, &msg)
	}

	parseMessagePayload(evt, &msg)
	return msg
}

func ParseHistoryMessage(chatJID string, hist *waProto.WebMessageInfo) ParsedMessage {
	var chat types.JID
	if parsed, err := types.ParseJID(chatJID); err == nil {
		chat = parsed
	}

	pm := ParsedMessage{
		Chat:      chat,
		ID:        hist.GetKey().GetID(),
		Timestamp: time.Unix(int64(hist.GetMessageTimestamp()), 0).UTC(),
		FromMe:    hist.GetKey().GetFromMe(),
	}
	if hist.Starred != nil {
		pm.StarredKnown = true
		pm.Starred = hist.GetStarred()
	}

	sender := strings.TrimSpace(hist.GetParticipant())
	if sender == "" {
		sender = strings.TrimSpace(hist.GetKey().GetParticipant())
	}
	if sender == "" {
		sender = strings.TrimSpace(hist.GetKey().GetRemoteJID())
	}
	pm.SenderJID = sender

	if raw := hist.GetMessage(); raw != nil {
		// whatsmeow unwraps live events before dispatch but not history
		// messages, so content inside ephemeral, view-once or
		// document-with-caption envelopes would otherwise be stored as
		// "(message)". Apply the same unwrapping, then carry over what the
		// envelopes said about the message.
		evt := (&events.Message{RawMessage: raw}).UnwrapRaw()
		if evt.Info.DeviceSentMeta != nil {
			applyDeviceSentDestination(evt.Info.DeviceSentMeta.DestinationJID, &pm)
		}
		if evt.IsEdit {
			pm.Edited = true
		}
		parseMessagePayload(evt, &pm)
	}
	return pm
}

func parseMessagePayload(evt *events.Message, pm *ParsedMessage) {
	leaf := extractWAProto(evt.Message, pm)
	if !pm.Edited && !evt.IsEdit && !pm.Revoked {
		if p := evt.Message.GetProtocolMessage(); p.GetType() == waE2E.ProtocolMessage_GROUP_MEMBER_LABEL_CHANGE {
			if label := p.GetMemberLabel(); label != nil && label.Label != nil && label.GetLabelTimestamp() > pm.MemberLabel.GetLabelTimestamp() {
				pm.MemberLabel = label
			}
		}
		if leaf == evt.Message && !pm.HasContent() && housekeepingOnly(evt) {
			pm.Housekeeping = true
			return
		}
	}
	markUnhandledPayload(leaf, pm)
	if pm.UnhandledPayload != "" {
		pm.PartialPayload = ""
	}
}

// HasContent reports whether parsing produced chat content. Unknown payloads
// still get a placeholder unless the entire message is known housekeeping.
func (pm ParsedMessage) HasContent() bool {
	return strings.TrimSpace(pm.Text) != "" ||
		pm.Media != nil ||
		pm.Poll != nil ||
		pm.PollVote != nil ||
		pm.PollAdd != nil ||
		pm.Call != nil ||
		pm.Location != nil ||
		pm.Revoked ||
		len(pm.Buttons) > 0 ||
		strings.TrimSpace(pm.ReactionToID) != "" ||
		strings.TrimSpace(pm.ReactionEmoji) != ""
}

// markUnhandledPayload records which payload field was present when extraction
// yielded nothing, so the placeholder row can be diagnosed instead of silently
// discarding content. Field names come from the protobuf descriptor, so new
// WhatsApp message types are reported without needing a code change here.
func markUnhandledPayload(m *waProto.Message, pm *ParsedMessage) {
	if m == nil || pm == nil || pm.HasContent() {
		return
	}
	var names []string
	m.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		switch fd.Name() {
		case "messageContextInfo":
			return true
		case "protocolMessage":
			// The type is what tells an internal control (key share, peer data
			// operation, history notification) from a mutation the parser missed;
			// the bare field name reported them all alike (#546).
			if protocol := m.GetProtocolMessage(); protocol != nil && protocol.Type != nil {
				names = append(names, "protocolMessage:"+protocol.GetType().String())
				return true
			}
		}
		names = append(names, string(fd.Name()))
		return true
	})
	if len(names) == 0 {
		return
	}
	sort.Strings(names)
	pm.UnhandledPayload = strings.Join(names, ",")
}

// extractWAProto returns the leaf message it ultimately extracted from, after
// unwrapping any device-sent, edited or protocol-edit wrappers. Callers use it
// to describe an unhandled payload: naming the wrapper instead of the leaf
// would report `protocolMessage` for every unhandled edit, which is exactly the
// case the diagnostic exists for.
func extractWAProto(m *waProto.Message, pm *ParsedMessage) *waProto.Message {
	if m == nil || pm == nil {
		return nil
	}

	if deviceSent := m.GetDeviceSentMessage(); deviceSent.GetMessage() != nil {
		applyDeviceSentDestination(deviceSent.GetDestinationJID(), pm)
		return extractWAProto(deviceSent.GetMessage(), pm)
	}
	if edited := m.GetEditedMessage().GetMessage(); edited != nil {
		if edited.MessageContextInfo == nil && m.MessageContextInfo != nil {
			edited.MessageContextInfo = m.MessageContextInfo
		}
		pm.Edited = true
		return extractWAProto(edited, pm)
	}
	if replacement, handled := extractProtocolMutation(m, pm); handled {
		if replacement != nil {
			return extractWAProto(replacement, pm)
		}
		return m
	}
	if inner := contentWrapper(m); inner != nil {
		leaf := extractWAProto(inner, pm)
		extractHDParent(m, pm)
		return leaf
	}
	if comment := m.GetCommentMessage(); comment.GetMessage() != nil {
		leaf := extractWAProto(comment.GetMessage(), pm)
		if target := comment.GetTargetMessageKey(); strings.TrimSpace(target.GetID()) != "" {
			id := strings.TrimSpace(target.GetID())
			if pm.ReplyToID != id {
				// Inner quoted content describes a different target.
				pm.ReplyToSenderJID = ""
				pm.ReplyToDisplay = ""
			}
			pm.ReplyToID = id
			if sender := strings.TrimSpace(target.GetParticipant()); sender != "" {
				pm.ReplyToSenderJID = sender
			}
		}
		return leaf
	}
	extractReaction(m, pm)
	extractPlainText(m, pm)
	extractMedia(m, pm)
	extractHDParent(m, pm)
	extractLocation(m, pm)
	extractContactText(m, pm)
	extractBusinessText(m, pm)
	extractBusinessHeaderMedia(m, pm)
	extractPoll(m, pm)
	extractPollAddOption(m, pm)
	extractPollUpdate(m, pm)
	extractCallLog(m, pm)
	extractAlbum(m, pm)

	if pm.HasContent() {
		pm.MentionedJIDs = []string{}
	}
	if ctx := contextInfoForMessage(m); ctx != nil {
		pm.MemberLabel = ctx.GetMemberLabel()
		pm.MentionedJIDs = append([]string{}, ctx.GetMentionedJID()...)
		if id := strings.TrimSpace(ctx.GetStanzaID()); id != "" {
			pm.ReplyToID = id
		}
		if sender := strings.TrimSpace(ctx.GetParticipant()); sender != "" {
			pm.ReplyToSenderJID = sender
		}
		if quoted := ctx.GetQuotedMessage(); quoted != nil {
			pm.ReplyToDisplay = strings.TrimSpace(displayTextForProto(quoted))
		}
		pm.ForwardingScore = ctx.GetForwardingScore()
		pm.IsForwarded = ctx.GetIsForwarded() || pm.ForwardingScore > 0
	}
	return m
}

func applyDeviceSentDestination(destination string, pm *ParsedMessage) {
	if pm == nil {
		return
	}
	pm.FromMe = true
	if chat, err := types.ParseJID(strings.TrimSpace(destination)); err == nil && !chat.IsEmpty() {
		pm.Chat = chat
	}
}

func extractProtocolMutation(m *waProto.Message, pm *ParsedMessage) (*waProto.Message, bool) {
	protocol := m.GetProtocolMessage()
	// GetType defaults to REVOKE. A history notification can carry a key
	// and omit the enum without deleting the referenced message.
	if protocol == nil || (protocol.Type == nil && protocol.HistorySyncNotification != nil) {
		return nil, false
	}
	switch protocol.GetType() {
	case waProto.ProtocolMessage_MESSAGE_EDIT:
		applyProtocolKey(protocol.GetKey(), pm)
		pm.Edited = true
		return protocol.GetEditedMessage(), true
	case waProto.ProtocolMessage_REVOKE:
		key := protocol.GetKey()
		if key == nil {
			return nil, false
		}
		applyProtocolKey(key, pm)
		pm.Text = ""
		pm.Media = nil
		pm.Revoked = true
		return nil, true
	default:
		return nil, false
	}
}

// A protocol key is relative to its sender. For incoming events its remote
// chat can be us, and fromMe describes the other person's message. Only an
// outgoing carrier can supply our own direction, including an admin revoke.
func applyProtocolKey(key *waProto.MessageKey, pm *ParsedMessage) {
	if key == nil || pm == nil {
		return
	}
	if id := strings.TrimSpace(key.GetID()); id != "" {
		pm.ID = id
	}
	if pm.Chat.IsEmpty() {
		if remote := strings.TrimSpace(key.GetRemoteJID()); remote != "" {
			if chat, err := types.ParseJID(remote); err == nil {
				pm.Chat = chat
			}
		}
	}
	if pm.FromMe && key.FromMe != nil {
		pm.FromMe = key.GetFromMe()
	}
	if participant := strings.TrimSpace(key.GetParticipant()); participant != "" {
		pm.SenderJID = participant
	}
}

func extractReaction(m *waProto.Message, pm *ParsedMessage) {
	if reaction := m.GetReactionMessage(); reaction != nil {
		pm.ReactionEmoji = reaction.GetText()
		if key := reaction.GetKey(); key != nil {
			pm.ReactionToID = key.GetID()
		}
	} else if encReaction := m.GetEncReactionMessage(); encReaction != nil {
		if key := encReaction.GetTargetMessageKey(); key != nil {
			pm.ReactionToID = key.GetID()
		}
	}
}

func extractPoll(m *waProto.Message, pm *ParsedMessage) {
	creation := pickPollCreation(m)
	if creation == nil {
		return
	}
	question := strings.TrimSpace(creation.GetName())
	options := make([]string, 0, len(creation.GetOptions()))
	for _, opt := range creation.GetOptions() {
		options = append(options, opt.GetOptionName())
	}
	pm.Poll = &Poll{
		Question:        question,
		Options:         options,
		SelectableCount: creation.GetSelectableOptionsCount(),
	}
	if pm.Text == "" && question != "" {
		pm.Text = "Poll: " + question
	}
}

// pickPollCreation returns the inner PollCreationMessage from any of the
// known V1/V2/V3/V4/V5/V6 fields, including FutureProofMessage wrappers.
func pickPollCreation(m *waProto.Message) *waProto.PollCreationMessage {
	if m == nil {
		return nil
	}
	if c := m.GetPollCreationMessage(); c != nil {
		return c
	}
	if c := m.GetPollCreationMessageV2(); c != nil {
		return c
	}
	if c := m.GetPollCreationMessageV3(); c != nil {
		return c
	}
	if c := m.GetPollCreationMessageV5(); c != nil {
		return c
	}
	if c := m.GetPollCreationMessageV6(); c != nil {
		return c
	}
	if fp := m.GetPollCreationMessageV4(); fp != nil {
		if inner := fp.GetMessage(); inner != nil {
			if c := inner.GetPollCreationMessage(); c != nil {
				return c
			}
			if c := inner.GetPollCreationMessageV2(); c != nil {
				return c
			}
			if c := inner.GetPollCreationMessageV3(); c != nil {
				return c
			}
			if c := inner.GetPollCreationMessageV5(); c != nil {
				return c
			}
			if c := inner.GetPollCreationMessageV6(); c != nil {
				return c
			}
		}
	}
	return nil
}

func extractPollUpdate(m *waProto.Message, pm *ParsedMessage) {
	update := m.GetPollUpdateMessage()
	if update == nil {
		return
	}
	key := update.GetPollCreationMessageKey()
	ref := &PollVoteRef{}
	if key != nil {
		ref.PollMessageID = strings.TrimSpace(key.GetID())
		ref.PollChatJID = strings.TrimSpace(key.GetRemoteJID())
		ref.PollSenderJID = strings.TrimSpace(key.GetParticipant())
	}
	ref.SenderTsMS = update.GetSenderTimestampMS()
	pm.PollVote = ref
	if pm.Text == "" {
		pm.Text = "Poll vote"
	}
}

func extractPollAddOption(m *waProto.Message, pm *ParsedMessage) {
	add := m.GetPollAddOptionMessage()
	if add != nil {
		pm.PollAdd = pollAddOptionRef(add.GetPollCreationMessageKey(), add.GetAddOption().GetOptionName())
		if pm.Text == "" {
			pm.Text = "Poll option added"
		}
		return
	}
	secret := m.GetSecretEncryptedMessage()
	if secret == nil || secret.GetSecretEncType() != waE2E.SecretEncryptedMessage_POLL_ADD_OPTION {
		return
	}
	pm.PollAdd = pollAddOptionRef(secret.GetTargetMessageKey(), "")
	if pm.Text == "" {
		pm.Text = "Poll option added"
	}
}

func pollAddOptionRef(key interface {
	GetID() string
	GetRemoteJID() string
	GetParticipant() string
}, option string) *PollAddOptionRef {
	ref := &PollAddOptionRef{Option: strings.TrimSpace(option)}
	if key != nil {
		ref.PollMessageID = strings.TrimSpace(key.GetID())
		ref.PollChatJID = strings.TrimSpace(key.GetRemoteJID())
		ref.PollSenderJID = strings.TrimSpace(key.GetParticipant())
	}
	return ref
}

func extractPlainText(m *waProto.Message, pm *ParsedMessage) {
	switch {
	case m.GetConversation() != "":
		pm.Text = m.GetConversation()
	case m.GetExtendedTextMessage() != nil:
		text := m.GetExtendedTextMessage()
		pm.Text = text.GetText()
		if text.BackgroundArgb != nil {
			pm.StatusBackground = fmt.Sprintf("#%08X", text.GetBackgroundArgb())
		}
		pm.StatusFont = int32(text.GetFont())
	case m.GetRichResponseMessage() != nil:
		pm.Text = richResponseText(m.GetRichResponseMessage())
	case m.GetEventMessage() != nil || m.GetEventInviteMessage() != nil:
		pm.Text = eventText(m)
	case m.GetGroupInviteMessage() != nil:
		pm.Text = groupInviteText(m.GetGroupInviteMessage())
	}
}

// Events arrive in live messages, history and quoted replies. Keep the
// absolute start and end times independent of the linked device's time zone.
func eventText(m *waProto.Message) string {
	var title, details, place, link, mapLink string
	var start, end int64
	var canceled bool
	label := "[Event]"
	if invite := m.GetEventInviteMessage(); invite != nil {
		label = "[Event invite]"
		title, details, place, link = invite.GetEventTitle(), invite.GetCaption(), invite.GetLocationName(), invite.GetCallLink()
		start, end = invite.GetStartTime(), invite.GetEndTime()
		status := invite.GetStatus()
		canceled = invite.GetIsCanceled() || status == waE2E.EventInviteMessage_CANCELED
		switch status {
		case waE2E.EventInviteMessage_SUSPENDED, waE2E.EventInviteMessage_DELETED,
			waE2E.EventInviteMessage_LEFT_EVENT, waE2E.EventInviteMessage_REMOVED_FROM_INVITE_LIST:
			label = "[Event invite, " + strings.ToLower(strings.ReplaceAll(status.String(), "_", " ")) + "]"
		}
	} else if event := m.GetEventMessage(); event != nil {
		title, details, link = event.GetName(), event.GetDescription(), event.GetJoinLink()
		start, end, canceled = event.GetStartTime(), event.GetEndTime(), event.GetIsCanceled()
		if loc := event.GetLocation(); loc != nil {
			place = strings.Trim(strings.TrimSpace(loc.GetName())+", "+strings.TrimSpace(loc.GetAddress()), ", ")
			mapLink = strings.TrimSpace(loc.GetURL())
			if mapLink == "" && loc.DegreesLatitude != nil && loc.DegreesLongitude != nil {
				mapLink = fmt.Sprintf("Coordinates %g, %g", loc.GetDegreesLatitude(), loc.GetDegreesLongitude())
			}
		}
	}
	if canceled {
		label = "[Canceled event]"
	}
	lines := []string{strings.TrimSpace(label + " " + title)}
	if start > 0 {
		lines = append(lines, "Start "+time.Unix(start, 0).UTC().Format(time.RFC3339))
	}
	if end > 0 {
		lines = append(lines, "End "+time.Unix(end, 0).UTC().Format(time.RFC3339))
	}
	for _, part := range []string{place, mapLink, details, link} {
		if value := strings.TrimSpace(part); value != "" {
			lines = append(lines, value)
		}
	}
	return strings.Join(lines, "\n")
}

func richResponseText(message *waE2E.AIRichResponseMessage) string {
	var lines []string
	var response richresponse.RichResponse
	if data := message.GetUnifiedResponse().GetData(); len(data) != 0 && json.Unmarshal(data, &response) == nil {
		for _, section := range response.Sections {
			if section.Model == nil {
				continue
			}
			for _, primitive := range section.Model.GetPrimitives() {
				switch primitive.(type) {
				case nil, *richresponse.GenAIBotThinkingStatusPrimitive, *richresponse.GenAIMetadataTextPrimitive:
					continue
				}
				if text := strings.TrimSpace(primitive.String()); text != "" {
					lines = append(lines, text)
				}
			}
		}
	}
	if len(lines) == 0 {
		for _, part := range message.GetSubmessages() {
			if text := strings.TrimSpace(part.GetMessageText()); text != "" {
				lines = append(lines, text)
			}
		}
	}
	return strings.Join(lines, "\n\n")
}

func clone(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

func extractAlbum(m *waProto.Message, pm *ParsedMessage) {
	album := m.GetAlbumMessage()
	if album == nil {
		return
	}
	if pm.Text == "" {
		imgs := album.GetExpectedImageCount()
		vids := album.GetExpectedVideoCount()
		switch {
		case imgs > 0 && vids > 0:
			pm.Text = fmt.Sprintf("[Album: %d images, %d videos]", imgs, vids)
		case imgs > 0:
			pm.Text = fmt.Sprintf("[Album: %d images]", imgs)
		case vids > 0:
			pm.Text = fmt.Sprintf("[Album: %d videos]", vids)
		default:
			pm.Text = "[Album]"
		}
	}
}

// These envelopes retain the outer identity while carrying ordinary content.
func contentWrapper(m *waProto.Message) *waProto.Message {
	if inner := m.GetAssociatedChildMessage().GetMessage(); inner != nil {
		return inner
	}
	return m.GetGroupStatusMentionMessage().GetMessage()
}

func groupInviteText(invite *waE2E.GroupInviteMessage) string {
	if caption := invite.GetCaption(); strings.TrimSpace(caption) != "" {
		return caption
	}
	if name := strings.TrimSpace(invite.GetGroupName()); name != "" {
		return "Group invite: " + name
	}
	return "[Group invite]"
}

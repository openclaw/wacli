package wa

import (
	"slices"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Match the subtype AND its protobuf body. An unfamiliar sibling may be
// content we cannot yet decode, even when HasContent is false.
var housekeepingBodies = map[waE2E.ProtocolMessage_Type]protoreflect.Name{
	// Key exchanges contain keys, IDs or an epoch, never chat content.
	waE2E.ProtocolMessage_APP_STATE_SYNC_KEY_SHARE:               "appStateSyncKeyShare",
	waE2E.ProtocolMessage_APP_STATE_SYNC_KEY_REQUEST:             "appStateSyncKeyRequest",
	waE2E.ProtocolMessage_SHARED_DEVICE_CONTACT_HASH_KEY_SHARE:   "sharedDeviceContactHashKeyShare",
	waE2E.ProtocolMessage_SHARED_DEVICE_CONTACT_HASH_KEY_REQUEST: "sharedDeviceContactHashKeyRequest",
	waE2E.ProtocolMessage_GROUP_ROOT_KEY_SHARE:                   "groupRootKeyShare",
	waE2E.ProtocolMessage_GROUP_ROOT_KEY_REQUEST:                 "groupRootKeyRequest",
	waE2E.ProtocolMessage_COMPANION_RECOVERY_KEY_DISTRIBUTION:    "companionRecoveryKeyDistribution",
	// The SDK consumes identity mappings. Sync processes the history chunk
	// and stores dated member labels separately from chat messages (#546).
	waE2E.ProtocolMessage_LID_MIGRATION_MAPPING_SYNC: "lidMigrationMappingSyncMessage",
	waE2E.ProtocolMessage_HISTORY_SYNC_NOTIFICATION:  "historySyncNotification",
	waE2E.ProtocolMessage_GROUP_MEMBER_LABEL_CHANGE:  "memberLabel",
}

func onlyFields(m protoreflect.Message, names ...protoreflect.Name) bool {
	if len(m.GetUnknown()) != 0 {
		return false
	}
	ok := true
	m.Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		ok = slices.Contains(names, fd.Name())
		return ok
	})
	return ok
}

func housekeepingOnly(evt *events.Message) bool {
	m := evt.Message
	p := m.GetProtocolMessage()
	// A group sender-key distribution can arrive separately under the same
	// message ID as the subsequent text or label change (#546).
	if p == nil && m.GetSenderKeyDistributionMessage() == nil {
		return false
	}
	if !onlyFields(m.ProtoReflect(), "protocolMessage", "senderKeyDistributionMessage", "messageContextInfo") {
		return false
	}
	// Check the enclosing messages too. Only unwrap transport containers.
	if raw := evt.RawMessage; raw != nil && raw != m {
		if sent := raw.GetDeviceSentMessage(); sent.GetMessage() != nil {
			if !onlyFields(raw.ProtoReflect(), "deviceSentMessage", "messageContextInfo") ||
				!onlyFields(sent.ProtoReflect(), "destinationJID", "message", "phash") {
				return false
			}
			raw = sent.GetMessage()
		}
		if ephemeral := raw.GetEphemeralMessage(); ephemeral.GetMessage() != nil {
			if !onlyFields(raw.ProtoReflect(), "ephemeralMessage", "messageContextInfo") ||
				!onlyFields(ephemeral.ProtoReflect(), "message") {
				return false
			}
			raw = ephemeral.GetMessage()
		}
		if raw != m {
			return false
		}
	}
	if p == nil {
		return true
	}
	body, ok := housekeepingBodies[p.GetType()]
	// A history notification can be identified by its field alone when the type is absent.
	if p.Type == nil && p.GetHistorySyncNotification() != nil {
		body, ok = "historySyncNotification", true
	}
	return ok && onlyFields(p.ProtoReflect(), "type", "key", "timestampMS", body)
}

package wa

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

// Diagnostics for what this device says to its own primary phone. Every
// peer message (a request to the phone), every protocol receipt sent back to
// it and every retry receipt sent to one of the account's own devices is
// reported as an event, with no message content and no phone number: only
// ids, types and device numbers. They are emitted only with --events, whose
// lines carry a timestamp, so a notification on the phone can be matched to
// what this device did just before it.
//
// whatsmeow sends some of these itself (app state key requests, retry
// receipts, history sync receipts). Its "Send" logger is handed every
// outgoing node, so the logger is where they are observed; no fork of
// whatsmeow is needed.

// peerSendInfo is what wacli knows about a peer message it is about to send.
type peerSendInfo struct {
	typ, peerRequestType, caller string
}

var peerSends sync.Map // types.MessageID -> peerSendInfo

// notePeerSend records a peer message wacli is about to send under id, so
// the node observer can name its type and caller.
func notePeerSend(id types.MessageID, msg *waE2E.Message, caller string) {
	typ, op := protocolMessageTypes(msg)
	peerSends.Store(id, peerSendInfo{typ: typ, peerRequestType: op, caller: caller})
}

func forgetPeerSend(id types.MessageID) { peerSends.Delete(id) }

// protocolMessageTypes names a protocol message's type and, for a peer data
// operation request, the operation.
func protocolMessageTypes(msg *waE2E.Message) (typ, op string) {
	pm := msg.GetProtocolMessage()
	if pm == nil {
		return "", ""
	}
	typ = pm.GetType().String()
	if req := pm.GetPeerDataOperationRequestMessage(); req != nil {
		op = req.GetPeerDataOperationRequestType().String()
	}
	if resp := pm.GetPeerDataOperationRequestResponseMessage(); resp != nil {
		op = resp.GetPeerDataOperationRequestType().String()
	}
	return typ, op
}

// internalHint is the type of the next peer message whatsmeow sends on its
// own, read from its log line just before the send.
type internalHint struct {
	typ, caller string
	at          time.Time
}

var pendingInternalPeerSend atomic.Pointer[internalHint]

const internalHintTTL = 5 * time.Second

// noteWhatsmeowLog reads whatsmeow log lines (at any level, before the level
// filter) that announce a peer message it is about to send.
func noteWhatsmeowLog(msg string) {
	if strings.HasPrefix(msg, "Sending key request for app state keys") {
		pendingInternalPeerSend.Store(&internalHint{
			typ: waE2E.ProtocolMessage_APP_STATE_SYNC_KEY_REQUEST.String(), caller: "whatsmeow/requestAppStateKeys", at: time.Now(),
		})
	}
}

// nodeObserver sees every node whatsmeow sends.
type nodeObserver struct {
	// own returns this account's phone number and LID addresses.
	own  func() (pn, lid types.JID)
	emit func(event string, data map[string]any)
}

func (o *nodeObserver) observeSent(n *waBinary.Node) {
	if o == nil || n == nil {
		return
	}
	switch n.Tag {
	case "message":
		if attrString(n.Attrs["category"]) != "peer" {
			return
		}
		id := attrString(n.Attrs["id"])
		data := map[string]any{"id": id, "push_priority": attrString(n.Attrs["push_priority"])}
		if v, ok := peerSends.LoadAndDelete(types.MessageID(id)); ok {
			info := v.(peerSendInfo)
			data["type"], data["peer_request_type"], data["caller"], data["source"] = info.typ, info.peerRequestType, info.caller, "wacli"
		} else if h := pendingInternalPeerSend.Swap(nil); h != nil && time.Since(h.at) < internalHintTTL {
			data["type"], data["caller"], data["source"], data["type_inferred"] = h.typ, h.caller, "whatsmeow", true
		} else {
			data["type"], data["caller"], data["source"] = "unknown", "whatsmeow", "whatsmeow"
		}
		o.emit("peer_message_sent", data)
	case "receipt":
		typ := attrString(n.Attrs["type"])
		switch typ {
		case string(types.ReceiptTypeHistorySync), string(types.ReceiptTypePeerMsg):
			o.emit("protocol_receipt_sent", map[string]any{"receipt_type": typ, "id": attrString(n.Attrs["id"])})
		case "retry":
			to, via := o.ownDevice(n.Attrs["to"]), "to"
			if to == nil {
				to, via = o.ownDevice(n.Attrs["participant"]), "participant"
			}
			if to == nil {
				return
			}
			data := map[string]any{"id": attrString(n.Attrs["id"]), "own_device": int(to.Device), "via": via}
			if child, ok := n.GetOptionalChildByTag("retry"); ok {
				data["count"] = attrString(child.Attrs["count"])
			}
			o.emit("retry_receipt_sent_to_own_device", data)
		}
	}
}

// ownDevice returns the address when it is one of this account's devices.
func (o *nodeObserver) ownDevice(v any) *types.JID {
	if v == nil || o.own == nil {
		return nil
	}
	var jid types.JID
	switch x := v.(type) {
	case types.JID:
		jid = x
	case string:
		parsed, err := types.ParseJID(x)
		if err != nil {
			return nil
		}
		jid = parsed
	default:
		return nil
	}
	pn, lid := o.own()
	if (!pn.IsEmpty() && jid.User == pn.User && jid.Server == pn.Server) ||
		(!lid.IsEmpty() && jid.User == lid.User && jid.Server == lid.Server) {
		return &jid
	}
	return nil
}

func attrString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case fmt.Stringer:
		return x.String()
	default:
		return fmt.Sprint(x)
	}
}

// emitDiagnostic writes a diagnostic event to the process-wide event sink
// (the same one libsignal diagnostics use). Nothing is written without
// --events, so ordinary command output is unchanged.
func emitDiagnostic(event string, data map[string]any) {
	if events := libsignalEvents.Load(); events.Enabled() {
		_ = events.Emit(event, data)
	}
}

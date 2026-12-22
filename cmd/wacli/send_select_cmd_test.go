package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/openclaw/wacli/internal/store"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func TestSendSelectCommandRegistered(t *testing.T) {
	cmd := newSendCmd(&rootFlags{})
	found := false
	for _, sub := range cmd.Commands() {
		if sub.Name() == "select" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("send select command was not registered")
	}
}

func TestValidateSelectRequestRequiresExactlyOneSelector(t *testing.T) {
	tests := []struct {
		name string
		req  selectRequest
		want string
	}{
		{name: "none", req: selectRequest{}, want: "exactly one"},
		{name: "two", req: selectRequest{Label: "Yes", ButtonID: "yes"}, want: "exactly one"},
		{name: "bad index", req: selectRequest{IndexSet: true}, want: "--index must be 1"},
		{name: "bad type", req: selectRequest{Label: "Yes", Type: "url"}, want: "--type must be"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateSelectRequest(tt.req)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}

	if err := validateSelectRequest(selectRequest{Label: "Yes", Type: "quick_reply"}); err != nil {
		t.Fatalf("valid request: %v", err)
	}
}

func TestResolveSelectOption(t *testing.T) {
	buttons := []store.Button{
		{Type: "list", DisplayText: "Menu"},
		{Type: "url", DisplayText: "Open", URL: "https://example.com"},
		{Type: "list_row", DisplayText: "Alpha", ID: "alpha"},
		{Type: "quick_reply", DisplayText: "Beta", ID: "beta", ResponseType: selectResponseButtons},
	}

	byLabel, err := resolveSelectOption(buttons, selectRequest{Label: " Alpha "})
	if err != nil {
		t.Fatalf("label select: %v", err)
	}
	if byLabel.Type != "list_row" || byLabel.ID != "alpha" || byLabel.ResponseType != selectResponseList {
		t.Fatalf("label select = %+v", byLabel)
	}

	byID, err := resolveSelectOption(buttons, selectRequest{ButtonID: " beta "})
	if err != nil {
		t.Fatalf("button-id select: %v", err)
	}
	if byID.Type != "quick_reply" || byID.ID != "beta" || byID.ResponseType != selectResponseButtons {
		t.Fatalf("button-id select = %+v", byID)
	}

	byIndex, err := resolveSelectOption(buttons, selectRequest{Index: 2, IndexSet: true})
	if err != nil {
		t.Fatalf("index select: %v", err)
	}
	if byIndex.ID != "beta" {
		t.Fatalf("index select ID = %q, want beta", byIndex.ID)
	}
}

func TestResolveSelectOptionUsesStoredIndexOrder(t *testing.T) {
	buttons := []store.Button{
		{Type: "quick_reply", DisplayText: "Second", ID: "second", ResponseType: selectResponseTemplate, Index: 2},
		{Type: "quick_reply", DisplayText: "First", ID: "first", ResponseType: selectResponseTemplate, Index: 1},
	}

	byIndex, err := resolveSelectOption(buttons, selectRequest{Index: 1, IndexSet: true})
	if err != nil {
		t.Fatalf("index select: %v", err)
	}
	if byIndex.ID != "first" || byIndex.Index != 1 {
		t.Fatalf("index select = %+v, want first stored index", byIndex)
	}
}

func TestResolveSelectOptionIgnoresNonSelectableMatches(t *testing.T) {
	buttons := []store.Button{
		{Type: "url", DisplayText: "Same", URL: "https://example.com"},
		{Type: "quick_reply", DisplayText: "Same", ID: "same", ResponseType: selectResponseButtons},
	}

	byLabel, err := resolveSelectOption(buttons, selectRequest{Label: "Same"})
	if err != nil {
		t.Fatalf("label select: %v", err)
	}
	if byLabel.ID != "same" {
		t.Fatalf("label select = %+v, want quick reply", byLabel)
	}
}

func TestResolveSelectOptionRejectsAmbiguousAndUnsupported(t *testing.T) {
	_, err := resolveSelectOption([]store.Button{
		{Type: "quick_reply", DisplayText: "Same", ID: "a"},
		{Type: "quick_reply", DisplayText: "Same", ID: "b"},
	}, selectRequest{Label: "Same"})
	if err == nil || !strings.Contains(err.Error(), "multiple options match") {
		t.Fatalf("ambiguous error = %v", err)
	}

	_, err = resolveSelectOption([]store.Button{
		{Type: "url", DisplayText: "Open", URL: "https://example.com"},
	}, selectRequest{Label: "Open"})
	if err == nil || !strings.Contains(err.Error(), "no selectable button or list options") {
		t.Fatalf("unsupported error = %v", err)
	}

	_, err = resolveSelectOption([]store.Button{
		{Type: "quick_reply", DisplayText: "Old", ID: "old"},
	}, selectRequest{Label: "Old"})
	if err == nil || !strings.Contains(err.Error(), "sync this message again with a newer wacli") {
		t.Fatalf("old quick reply error = %v", err)
	}
}

func TestBuildSelectResponseMessageListRowSendsQuotedText(t *testing.T) {
	msg, err := buildSelectResponseMessage(types.JID{User: "15557654321", Server: types.DefaultUserServer}, selectOption{
		Type:         "list_row",
		DisplayText:  "Alpha",
		ID:           "alpha",
		Description:  "First item",
		ResponseType: selectResponseList,
	}, store.Message{MsgID: "inbound1", SenderJID: "15551234567@s.whatsapp.net"}, selectRequest{})
	if err != nil {
		t.Fatalf("build list response: %v", err)
	}
	resp := msg.GetExtendedTextMessage()
	if resp == nil {
		t.Fatalf("missing ExtendedTextMessage")
	}
	if resp.GetText() != "Alpha" {
		t.Fatalf("list response = %+v", resp)
	}
	if resp.GetContextInfo().GetStanzaID() != "inbound1" || resp.GetContextInfo().GetParticipant() != "15551234567@s.whatsapp.net" {
		t.Fatalf("context = %+v", resp.GetContextInfo())
	}
}

func TestBuildSelectResponseMessageClassicButtonSendsQuotedText(t *testing.T) {
	msg, err := buildSelectResponseMessage(types.JID{User: "15557654321", Server: types.DefaultUserServer}, selectOption{
		Type:         "quick_reply",
		DisplayText:  "Yes",
		ID:           "yes",
		ResponseType: selectResponseButtons,
	}, store.Message{MsgID: "inbound2"}, selectRequest{})
	if err != nil {
		t.Fatalf("build button response: %v", err)
	}
	resp := msg.GetExtendedTextMessage()
	if resp == nil {
		t.Fatalf("missing ExtendedTextMessage")
	}
	if resp.GetText() != "Yes" {
		t.Fatalf("button response = %+v", resp)
	}
	if msg.GetButtonsResponseMessage() != nil || !proto.Equal(resp.GetContextInfo(), &waProto.ContextInfo{StanzaID: proto.String("inbound2")}) {
		t.Fatalf("default button reply changed: %v", msg)
	}
}

func TestSendSelectNativeButtonWire(t *testing.T) {
	target := store.Message{
		MsgID:     "menu-1",
		SenderJID: "123:7@s.whatsapp.net",
		Text:      "Choose a lesson",
		Buttons: []store.Button{
			{Type: "quick_reply", ResponseType: selectResponseButtons, Subtype: int32(waProto.ButtonsMessage_Button_RESPONSE), ID: "$0", DisplayText: "Algebra", Index: 1},
			{Type: "quick_reply", ResponseType: selectResponseButtons, Subtype: int32(waProto.ButtonsMessage_Button_RESPONSE), ID: "$1", DisplayText: "Geometry", Index: 2},
		},
	}
	req := selectRequest{ButtonID: "$1", NativeButton: true}
	opt, err := resolveSelectOption(target.Buttons, req)
	if err != nil {
		t.Fatal(err)
	}
	got, err := buildSelectResponseMessage(types.NewJID("456", types.HiddenUserServer), opt, target, req)
	if err != nil {
		t.Fatal(err)
	}
	want := &waProto.Message{ButtonsResponseMessage: &waProto.ButtonsResponseMessage{
		SelectedButtonID: proto.String("$1"),
		Response:         &waProto.ButtonsResponseMessage_SelectedDisplayText{SelectedDisplayText: "Geometry"},
		Type:             waProto.ButtonsResponseMessage_DISPLAY_TEXT.Enum(),
		ContextInfo: &waProto.ContextInfo{
			StanzaID:    proto.String("menu-1"),
			Participant: proto.String("123@s.whatsapp.net"),
			QuotedMessage: &waProto.Message{ButtonsMessage: &waProto.ButtonsMessage{
				ContentText: proto.String("Choose a lesson"),
				Buttons: []*waProto.ButtonsMessage_Button{
					{
						ButtonID:   proto.String("$0"),
						ButtonText: &waProto.ButtonsMessage_Button_ButtonText{DisplayText: proto.String("Algebra")},
						Type:       waProto.ButtonsMessage_Button_RESPONSE.Enum(),
					},
					{
						ButtonID:   proto.String("$1"),
						ButtonText: &waProto.ButtonsMessage_Button_ButtonText{DisplayText: proto.String("Geometry")},
						Type:       waProto.ButtonsMessage_Button_RESPONSE.Enum(),
					},
				},
			}},
		},
	}}
	marshal := proto.MarshalOptions{Deterministic: true}
	wire, err := marshal.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := marshal.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(wire, expected) {
		t.Fatalf("wire message = %v, want %v", got, want)
	}
}

func TestSendSelectNativeButtonContext(t *testing.T) {
	chat := types.NewJID("123", types.DefaultUserServer)
	menu := store.Message{MsgID: "menu", Text: "Continue?", Buttons: []store.Button{
		{Type: "quick_reply", ResponseType: selectResponseButtons, Subtype: int32(waProto.ButtonsMessage_Button_RESPONSE), ID: "yes", DisplayText: "Yes"},
	}}
	ctx, err := buildSelectContextInfo(chat, menu, "", true)
	if err != nil || ctx.GetParticipant() != chat.String() {
		t.Fatalf("missing direct sender: context=%v err=%v", ctx, err)
	}
	menu.Revoked = true
	if _, err := buildSelectContextInfo(chat, menu, "", true); err == nil {
		t.Fatal("quoted a revoked menu")
	}
}

func TestSendSelectNativeButtonRejectsUnverifiedMenu(t *testing.T) {
	chat := types.NewJID("123", types.DefaultUserServer)
	menu := store.Message{MsgID: "old", Text: "Choose", Buttons: []store.Button{
		{Type: "quick_reply", ResponseType: selectResponseButtons, ID: "unverified", DisplayText: "Open"},
	}}
	opt, err := resolveSelectOption(menu.Buttons, selectRequest{ButtonID: "unverified"})
	if err != nil {
		t.Fatal(err)
	}
	if msg, err := buildSelectResponseMessage(chat, opt, menu, selectRequest{}); err != nil || msg.GetExtendedTextMessage().GetText() != "Open" {
		t.Fatalf("default selection changed: %v, %v", msg, err)
	}
	if msg, err := buildSelectResponseMessage(chat, opt, menu, selectRequest{NativeButton: true}); msg != nil || err == nil || !strings.Contains(err.Error(), "classic button menu") {
		t.Fatalf("unverified menu accepted: %v, %v", msg, err)
	}
}

func TestSendSelectNativeButtonLeavesOtherResponsesUnchanged(t *testing.T) {
	chat := types.NewJID("123", types.DefaultUserServer)
	target := store.Message{MsgID: "menu"}
	for _, kind := range []string{selectResponseList, selectResponseTemplate, selectResponseInteractive, selectResponseButtons} {
		opt := selectOption{Type: "quick_reply", ResponseType: kind, ID: "yes", DisplayText: "Yes", Index: 1}
		if kind == selectResponseList {
			opt.Type = "list_row"
		}
		if kind == selectResponseButtons {
			opt.Subtype = int32(waProto.ButtonsMessage_Button_NATIVE_FLOW)
		}
		want, wantErr := buildSelectResponseMessage(chat, opt, target, selectRequest{})
		got, err := buildSelectResponseMessage(chat, opt, target, selectRequest{NativeButton: true})
		if !proto.Equal(got, want) || fmt.Sprint(err) != fmt.Sprint(wantErr) {
			t.Errorf("%s: got %v, %v, want %v, %v", kind, got, err, want, wantErr)
		}
	}
}

func TestSendSelectNativeButtonDelegation(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	dir := lockedDelegateStore(t)
	server := startPresenceDelegateTestSocket(t, dir, func(req sendDelegateRequest) sendDelegateResponse {
		return sendDelegateResponse{OK: true, Sent: true, Target: req.ID, SelectedOption: &selectOption{ID: req.ButtonID}}
	})
	defer server.stop()
	stdout, stderr, err := runPresenceDelegateHelper(t, []string{
		"--store", dir, "--json", "send", "select", "--to", "Test Bot", "--id", "menu-1",
		"--button-id", "$1", "--experimental-native-button-response",
	})
	if err != nil {
		t.Fatalf("send select: %v stderr=%q", err, stderr)
	}
	if req := server.nextRequest(t); req.Kind != nativeButtonResponseKind || req.Kind == buttonListSelectKind {
		t.Fatalf("expected a distinct native request, got %q", req.Kind)
	}
	if !strings.Contains(stdout, `"target":"menu-1"`) || !strings.Contains(stdout, `"id":"$1"`) {
		t.Fatalf("missing delegated selection: %s", stdout)
	}
}

func TestBuildSelectResponseMessageTemplateAndNativeFlow(t *testing.T) {
	msg, err := buildSelectResponseMessage(types.JID{User: "15557654321", Server: types.DefaultUserServer}, selectOption{
		Type:         "quick_reply",
		DisplayText:  "Book",
		ID:           "book",
		ResponseType: selectResponseTemplate,
		Index:        2,
	}, store.Message{MsgID: "inbound3"}, selectRequest{})
	if err != nil {
		t.Fatalf("build template response: %v", err)
	}
	tbr := msg.GetTemplateButtonReplyMessage()
	if tbr == nil {
		t.Fatalf("missing TemplateButtonReplyMessage")
	}
	if tbr.GetSelectedID() != "book" || tbr.GetSelectedDisplayText() != "Book" || tbr.GetSelectedIndex() != 1 {
		t.Fatalf("template response = %+v", tbr)
	}

	_, err = buildSelectResponseMessage(types.JID{User: "15557654321", Server: types.DefaultUserServer}, selectOption{
		Type:         "quick_reply",
		DisplayText:  "Cancel",
		ID:           "cancel",
		ResponseType: selectResponseInteractive,
	}, store.Message{MsgID: "inbound4"}, selectRequest{})
	if err == nil || !strings.Contains(err.Error(), "native-flow quick replies are not supported") {
		t.Fatalf("native flow error = %v", err)
	}
}

func TestBuildSelectResponseMessageRequiresSenderForUnsyncedGroup(t *testing.T) {
	group := types.JID{User: "12345", Server: types.GroupServer}
	_, err := buildSelectResponseMessage(group, selectOption{
		Type:         "quick_reply",
		DisplayText:  "Yes",
		ID:           "yes",
		ResponseType: selectResponseButtons,
	}, store.Message{MsgID: "inbound5"}, selectRequest{})
	if err == nil || !strings.Contains(err.Error(), "--sender is required") {
		t.Fatalf("missing sender error = %v", err)
	}

	msg, err := buildSelectResponseMessage(group, selectOption{
		Type:         "quick_reply",
		DisplayText:  "Yes",
		ID:           "yes",
		ResponseType: selectResponseButtons,
	}, store.Message{MsgID: "inbound5"}, selectRequest{Sender: "15551234567@s.whatsapp.net"})
	if err != nil {
		t.Fatalf("group sender override: %v", err)
	}
	if got := msg.GetExtendedTextMessage().GetContextInfo().GetParticipant(); got != "15551234567@s.whatsapp.net" {
		t.Fatalf("participant = %q", got)
	}
}

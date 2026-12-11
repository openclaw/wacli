package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestLabelsCommandsAreOffline(t *testing.T) {
	cmd := newLabelsCmd(&rootFlags{})
	for _, name := range []string{"list", "show"} {
		sub, _, err := cmd.Find([]string{name})
		if err != nil || sub == cmd {
			t.Fatalf("missing %s", name)
		}
		if !strings.Contains(sub.Short, "observed") && !strings.Contains(sub.Short, "observed,") {
			t.Fatal(sub.Short)
		}
	}
}

func TestLabelWriteCommandsAreRegistered(t *testing.T) {
	labels := newLabelsCmd(&rootFlags{})
	for _, name := range []string{"edit", "delete"} {
		if sub, _, err := labels.Find([]string{name}); err != nil || sub == labels {
			t.Fatalf("missing labels %s", name)
		}
	}
	// A new label needs an account-wide ID the observed cache cannot vouch for.
	if sub, _, err := labels.Find([]string{"create"}); err == nil && sub != labels {
		t.Fatal("labels create must not exist")
	}
	chats := newChatsCmd(&rootFlags{})
	for _, name := range []string{"label", "unlabel"} {
		if sub, _, err := chats.Find([]string{name}); err != nil || sub == chats {
			t.Fatalf("missing chats %s", name)
		}
	}
}

func TestValidateLabelWrite(t *testing.T) {
	name, blank := "Donos", "  "
	color := int32(2)
	for _, tc := range []struct {
		req  sendDelegateRequest
		want string
	}{
		{sendDelegateRequest{Kind: labelChatKind, LabelAction: "label", To: "123", LabelRef: "3"}, ""},
		{sendDelegateRequest{Kind: labelChatKind, LabelAction: "unlabel", To: "123"}, "--label is required"},
		{sendDelegateRequest{Kind: labelChatKind, LabelAction: "label", LabelRef: "3"}, "--chat is required"},
		{sendDelegateRequest{Kind: labelChatKind, LabelAction: "tag", To: "123", LabelRef: "3"}, "unsupported label chat action"},
		{sendDelegateRequest{Kind: labelEditKind, LabelAction: "create", LabelName: &name}, "unsupported label action"},
		{sendDelegateRequest{Kind: labelEditKind, LabelAction: "edit", LabelID: "4", LabelName: &name}, ""},
		{sendDelegateRequest{Kind: labelEditKind, LabelAction: "edit", LabelID: "  ", LabelName: &blank}, "--id is required"},
		{sendDelegateRequest{Kind: labelEditKind, LabelAction: "edit", LabelID: "4"}, "pass --name, --color or both"},
		{sendDelegateRequest{Kind: labelEditKind, LabelAction: "edit", LabelID: "4", LabelColor: &color}, ""},
		{sendDelegateRequest{Kind: labelEditKind, LabelAction: "delete"}, "--id is required"},
		{sendDelegateRequest{Kind: labelEditKind, LabelAction: "rename", LabelID: "4"}, "unsupported label action"},
	} {
		err := validateLabelWrite(tc.req)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Fatalf("%+v: err = %v, want %q", tc.req, err, tc.want)
		}
	}
}

func TestExplainLabelDelegateError(t *testing.T) {
	err := explainLabelDelegateError(fmt.Errorf(`unsupported send kind %q`, labelChatKind), labelChatKind)
	if err == nil || !strings.Contains(err.Error(), "restart `wacli sync`") {
		t.Fatalf("err = %v", err)
	}
}

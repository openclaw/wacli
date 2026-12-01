package main

import (
	"testing"

	"github.com/openclaw/wacli/internal/guard"
)

func TestDelegateRefusesOutboundWhenWritesOff(t *testing.T) {
	prev := guard.ModeHook
	t.Cleanup(func() { guard.ModeHook = prev })
	for _, tc := range []struct {
		mode    guard.Mode
		kind    string
		refused bool
	}{
		{guard.Off, "text", true},
		{guard.Off, sendStatusKind, true},
		{guard.Off, markReadKind, true},
		{guard.Off, contactsSaveKind, true},
		{guard.Off, mediaDownloadKind, false},
		{guard.Off, contactsCheckKind, false},
		{guard.Ask, "text", false},
		{guard.On, markReadKind, false},
	} {
		guard.ModeHook = func() guard.State { return guard.State{Mode: tc.mode} }
		if got := delegateWriteGate(tc.kind) != nil; got != tc.refused {
			t.Errorf("mode %s kind %s: refused=%v, want %v", tc.mode, tc.kind, got, tc.refused)
		}
	}
}

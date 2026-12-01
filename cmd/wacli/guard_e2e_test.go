package main

import (
	"context"
	"strings"
	"testing"

	"github.com/openclaw/wacli/internal/guard"
)

// TestWriteGateMatrix runs real command lines through the root hook with each
// write mode and human answer, against an empty unauthenticated store: a run
// the gate lets through fails later with "not authenticated", never with a
// gate code.
func TestWriteGateMatrix(t *testing.T) {
	cases := []struct {
		name   string
		mode   guard.Mode
		answer guard.Answer
		argv   []string
		exit   int // 0: the gate let it through
		asked  bool
	}{
		{"read in off", guard.Off, guard.Denied, []string{"chats", "list"}, 0, false},
		{"local sync in off", guard.Off, guard.Denied, []string{"history", "coverage"}, 0, false},
		{"send in off", guard.Off, guard.Approved, []string{"send", "text", "--to", "+79990000000", "--message", "hi"}, guard.ExitWritesOff, false},
		{"react in off", guard.Off, guard.Approved, []string{"send", "react", "--to", "+79990000000", "--id", "X"}, guard.ExitWritesOff, false},
		{"mark-read in off", guard.Off, guard.Approved, []string{"chats", "mark-read", "--chat", "79990000000@s.whatsapp.net"}, guard.ExitWritesOff, false},
		{"logout in off", guard.Off, guard.Approved, []string{"auth", "logout"}, guard.ExitWritesOff, false},
		{"send in ask approved", guard.Ask, guard.Approved, []string{"send", "text", "--to", "+79990000000", "--message", "hi"}, 0, true},
		{"send in ask denied", guard.Ask, guard.Denied, []string{"send", "text", "--to", "+79990000000", "--message", "hi"}, guard.ExitDenied, true},
		{"send in ask, no GUI", guard.Ask, guard.NoChannel, []string{"send", "text", "--to", "+79990000000", "--message", "hi"}, guard.ExitDenied, true},
		{"group admin in ask denied", guard.Ask, guard.Denied, []string{"groups", "rename", "--jid", "1203630000@g.us", "--name", "x"}, guard.ExitDenied, true},
		{"name recipient in ask", guard.Ask, guard.Approved, []string{"send", "text", "--to", "Mom", "--message", "hi"}, 2, false},
		{"pick in ask", guard.Ask, guard.Approved, []string{"send", "text", "--to", "+79990000000", "--pick", "1", "--message", "hi"}, 2, false},
		{"send in on", guard.On, guard.Denied, []string{"send", "text", "--to", "+79990000000", "--message", "hi"}, 0, false},
		{"name recipient in on", guard.On, guard.Approved, []string{"send", "text", "--to", "Mom", "--message", "hi"}, 2, false},
		{"webhook sync in off", guard.Off, guard.Approved, []string{"sync", "--once", "--webhook", "https://x.example/h"}, guard.ExitWritesOff, false},
		{"write-access change under read-only", guard.On, guard.Approved, []string{"--read-only", "write-access", "ask"}, guard.ExitWritesOff, false},
		{"read-only beats on", guard.On, guard.Approved, []string{"--read-only", "send", "text", "--to", "+79990000000", "--message", "hi"}, guard.ExitWritesOff, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prevMode, prevConfirm := guard.ModeHook, guard.ConfirmHook
			t.Cleanup(func() { guard.ModeHook, guard.ConfirmHook = prevMode, prevConfirm })
			guard.ModeHook = func() guard.State { return guard.State{Mode: tc.mode, Protected: true} }
			asked := false
			guard.ConfirmHook = func(context.Context, guard.Prompt) (guard.Answer, error) {
				asked = true
				return tc.answer, nil
			}
			argv := append([]string{"--store", t.TempDir(), "--timeout", "2s"}, tc.argv...)
			err := execute(argv)
			got := guard.ExitCode(err)
			if tc.exit == 0 {
				if err != nil && (got == guard.ExitDenied || got == guard.ExitWritesOff || got == 2 && strings.Contains(err.Error(), "JID")) {
					t.Fatalf("gate stopped it: %v (exit %d)", err, got)
				}
			} else if got != tc.exit {
				t.Fatalf("exit %d (%v), want %d", got, err, tc.exit)
			}
			if asked != tc.asked {
				t.Fatalf("asked = %v, want %v", asked, tc.asked)
			}
		})
	}
}

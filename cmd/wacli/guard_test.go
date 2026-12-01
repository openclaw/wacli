package main

import (
	"context"
	"testing"

	"github.com/openclaw/wacli/internal/guard"
	"github.com/spf13/cobra"
)

func TestEveryCommandIsClassified(t *testing.T) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Runnable() {
			if path := commandPath(c); guard.Classify(path) == guard.Unknown {
				t.Errorf("command %q has no write class: add it to internal/guard/classify.go", path)
			}
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(buildRootCmd(&rootFlags{}))
}

func TestSendIsRefusedWhenWritesAreOff(t *testing.T) {
	prevMode, prevConfirm := guard.ModeHook, guard.ConfirmHook
	t.Cleanup(func() { guard.ModeHook, guard.ConfirmHook = prevMode, prevConfirm })
	guard.ModeHook = func() guard.State { return guard.State{Mode: guard.Off, Protected: true} }
	asked := false
	guard.ConfirmHook = func(context.Context, guard.Prompt) (guard.Answer, error) {
		asked = true
		return guard.Approved, nil
	}

	err := execute([]string{"--store", t.TempDir(), "send", "text", "--to", "+79990000000", "--message", "hi"})
	if guard.ExitCode(err) != guard.ExitWritesOff {
		t.Fatalf("send with writes off: %v (exit %d)", err, guard.ExitCode(err))
	}
	if asked {
		t.Fatal("writes off must refuse without asking")
	}
}

func TestAskModeRefusesNameRecipientBeforeConnecting(t *testing.T) {
	prevMode, prevConfirm := guard.ModeHook, guard.ConfirmHook
	t.Cleanup(func() { guard.ModeHook, guard.ConfirmHook = prevMode, prevConfirm })
	guard.ModeHook = func() guard.State { return guard.State{Mode: guard.Ask, Protected: true} }
	guard.ConfirmHook = func(context.Context, guard.Prompt) (guard.Answer, error) { return guard.Approved, nil }

	err := execute([]string{"--store", t.TempDir(), "send", "text", "--to", "Mom", "--message", "hi"})
	if guard.ExitCode(err) != 2 {
		t.Fatalf("name recipient in ask: %v (exit %d)", err, guard.ExitCode(err))
	}
}

func TestDeniedSendNeverRuns(t *testing.T) {
	prevMode, prevConfirm := guard.ModeHook, guard.ConfirmHook
	t.Cleanup(func() { guard.ModeHook, guard.ConfirmHook = prevMode, prevConfirm })
	guard.ModeHook = func() guard.State { return guard.State{Mode: guard.Ask, Protected: true} }
	var body string
	guard.ConfirmHook = func(_ context.Context, p guard.Prompt) (guard.Answer, error) {
		body = p.Body
		return guard.Denied, nil
	}

	err := execute([]string{"--store", t.TempDir(), "--json", "send", "text", "--to", "+79990000000", "--message", "привет"})
	if guard.ExitCode(err) != guard.ExitDenied {
		t.Fatalf("denied send: %v (exit %d)", err, guard.ExitCode(err))
	}
	if body == "" {
		t.Fatal("the user was never shown the action")
	}
}

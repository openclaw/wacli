package main

import (
	"context"
	"os"
	"testing"

	"github.com/openclaw/wacli/internal/guard"
)

// TestMain runs the upstream command tests with writes on, as wacli behaved
// before the better-wa-cli write gate. Upstream tests run subcommands without
// the root hook, so the run-time class check is off here; internal/guard tests it.
func TestMain(m *testing.M) {
	guard.ModeHook = func() guard.State { return guard.State{Mode: guard.On, Protected: true} }
	guard.ConfirmHook = func(context.Context, guard.Prompt) (guard.Answer, error) { return guard.Denied, nil }
	guard.StrictClassCheck = false
	os.Exit(m.Run())
}

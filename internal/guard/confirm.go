package guard

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Answer is the human's reply to a confirmation.
type Answer int

const (
	// Denied: the human said no, closed the dialog or let it time out.
	Denied Answer = iota
	// Approved: an explicit yes.
	Approved
	// NoChannel: there is no way to reach a human here (no GUI, no terminal).
	NoChannel
)

// dialogTimeout is how long a dialog waits; no answer counts as no.
const dialogTimeout = 90 * time.Second

// Prompt is what the human is asked.
type Prompt struct {
	Title  string
	Body   string
	Accept string
}

// Confirmer asks a human. Tests replace it.
type Confirmer func(ctx context.Context, p Prompt) (Answer, error)

// ConfirmHook, when set by Go test code, answers confirmations instead of a human.
var ConfirmHook Confirmer

// Confirm asks the human in a macOS dialog. There is no terminal fallback: a
// terminal may belong to the agent that runs wacli, so elsewhere it reports
// NoChannel and the action is refused (fail closed).
func Confirm(ctx context.Context, p Prompt) (Answer, error) {
	if ConfirmHook != nil {
		return ConfirmHook(ctx, p)
	}
	if runtime.GOOS == "darwin" {
		return confirmDarwin(ctx, p)
	}
	return NoChannel, nil
}

// darwinScript receives title, body and accept label as argv, so nothing the
// message contains is ever parsed as AppleScript.
const darwinScript = `on run argv
	set theTitle to item 1 of argv
	set theBody to item 2 of argv
	set acceptLabel to item 3 of argv
	set r to display dialog theBody with title theTitle buttons {"Отмена", acceptLabel} default button "Отмена" cancel button "Отмена" with icon caution giving up after %d
	if gave up of r then return "TIMEOUT"
	if button returned of r is acceptLabel then return "ALLOW"
	return "DENY"
end run`

func confirmDarwin(ctx context.Context, p Prompt) (Answer, error) {
	ctx, cancel := context.WithTimeout(ctx, dialogTimeout+5*time.Second)
	defer cancel()
	script := fmt.Sprintf(darwinScript, int(dialogTimeout.Seconds()))
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, "--", p.Title, p.Body, p.Accept)
	outBytes, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && strings.Contains(string(exitErr.Stderr), "-128") {
			return Denied, nil
		}
		if ctx.Err() != nil {
			return Denied, nil
		}
		return NoChannel, fmt.Errorf("confirmation dialog failed: %w", err)
	}
	if strings.TrimSpace(string(outBytes)) == "ALLOW" {
		return Approved, nil
	}
	return Denied, nil
}

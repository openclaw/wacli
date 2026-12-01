package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/openclaw/wacli/internal/guard"
	"github.com/openclaw/wacli/internal/lock"
	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/resolve"
)

// Exit codes beyond guard's 3 and 4, shared with better-tg-cli.
const (
	exitUsage       = 2
	exitNotLoggedIn = 5
)

// cliError is the machine-readable shape of a failure: a stable code for
// agents, the exit code, and an optional next step.
type cliError struct {
	Code       string             `json:"code"`
	Exit       int                `json:"-"`
	Message    string             `json:"message"`
	Hint       string             `json:"hint,omitempty"`
	Candidates []candidateSummary `json:"candidates,omitempty"`
}

type candidateSummary struct {
	JID  string `json:"jid"`
	Name string `json:"name,omitempty"`
	Kind string `json:"kind,omitempty"`
}

// ambiguousError is a name that matches several chats or contacts.
type ambiguousError struct {
	msg        string
	candidates []resolve.Candidate
}

func (e *ambiguousError) Error() string { return e.msg }

var usagePrefixes = []string{
	"unknown command", "unknown flag", "unknown shorthand flag", "flag needs an argument",
	"invalid argument", "required flag(s)", "accepts ", "requires at least", "requires at most",
	"bad flag syntax", "if any flags in the group",
}

var guardHints = map[string]string{
	"writes_off":          "writes are off; tell the user, only they can change the write mode",
	"denied":              "the user said no or did not answer; do not retry unless they ask again",
	"no_human_channel":    "the user has to run this command in their own terminal",
	"ambiguous_recipient": "find the JID with `wacli --read-only --json chats list --query <name>` or `contacts search <name>` and pass it",
	"too_long_to_review":  "split the text into shorter messages",
	"not_confirmed":       "the user did not confirm the write mode",
}

// classifyError maps any error to the contract. It never changes what a
// command did; it only labels the failure.
func classifyError(err error) cliError {
	msg := err.Error()
	var ge *guard.Error
	if errors.As(err, &ge) {
		return cliError{Code: ge.Reason, Exit: ge.Code, Message: msg, Hint: guardHints[ge.Reason]}
	}
	var ae *ambiguousError
	if errors.As(err, &ae) {
		ce := cliError{Code: "ambiguous_recipient", Exit: exitUsage, Message: msg, Hint: guardHints["ambiguous_recipient"]}
		for _, c := range ae.candidates {
			ce.Candidates = append(ce.Candidates, candidateSummary{JID: c.JID, Name: strings.TrimSpace(c.Name), Kind: string(c.Kind)})
		}
		return ce
	}
	for _, p := range usagePrefixes {
		if strings.HasPrefix(msg, p) {
			return cliError{Code: "usage", Exit: exitUsage, Message: msg, Hint: "check the command with `wacli help <group> <command>`"}
		}
	}
	switch {
	case strings.Contains(msg, "not authenticated"):
		return cliError{Code: "not_logged_in", Exit: exitNotLoggedIn, Message: msg, Hint: "link the device: `wacli onboard --json` (browser page), or `wacli --json --events auth --phone <number>` (pairing code) or `--qr-format png` (QR file) to relay to the user"}
	case strings.Contains(msg, "logged out") || strings.Contains(msg, "session revoked") || strings.Contains(msg, "logged_out"):
		return cliError{Code: "logged_out", Exit: exitNotLoggedIn, Message: msg, Hint: "the device was unlinked on the phone; run `wacli onboard --json` again"}
	case errors.Is(err, lock.ErrLocked):
		return cliError{Code: "store_locked", Exit: 1, Message: msg, Hint: "another wacli is using the store; retry once with --lock-wait 30s"}
	case errors.Is(err, sql.ErrNoRows):
		return cliError{Code: "not_found", Exit: 1, Message: "not found in the local mirror", Hint: "check the chat JID and message ID, or sync first"}
	case errors.Is(err, context.DeadlineExceeded):
		return cliError{Code: "timeout", Exit: 1, Message: msg, Hint: "raise --timeout or sync first"}
	}
	return cliError{Code: "error", Exit: 1, Message: msg}
}

// exitCode is the process exit code for err.
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	return classifyError(err).Exit
}

// writeErrorContract prints a failure. With --json it is one envelope on
// stdout, the same stream as success, so an agent never has to merge streams:
// {"success":false,"data":null,"error":"…","error_code":"…","hint":"…","candidates":[…]}.
// A closed stdout falls back to stderr, so the error is never lost.
// Otherwise it is the message (and hint) on stderr.
func writeErrorContract(stdout, stderr io.Writer, asJSON bool, err error) {
	ce := classifyError(err)
	if asJSON {
		var buf strings.Builder
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(struct {
			Success    bool               `json:"success"`
			Data       any                `json:"data"`
			Error      string             `json:"error"`
			ErrorCode  string             `json:"error_code"`
			Hint       string             `json:"hint,omitempty"`
			Candidates []candidateSummary `json:"candidates,omitempty"`
		}{false, nil, ce.Message, ce.Code, ce.Hint, ce.Candidates})
		if _, werr := io.WriteString(stdout, buf.String()); werr != nil {
			_, _ = io.WriteString(stderr, buf.String())
		}
		return
	}
	_, _ = fmt.Fprintln(stderr, out.SanitizeHuman(ce.Message))
	if ce.Hint != "" {
		_, _ = fmt.Fprintln(stderr, out.SanitizeHuman("hint: "+ce.Hint))
	}
}

// argsWantJSON finds --json in argv when cobra failed before parsing flags
// (an unknown command), so even that failure is printed as JSON.
func argsWantJSON(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--json" || a == "--json=true" {
			return true
		}
	}
	return false
}

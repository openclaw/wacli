package passkey

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// FIDO2 signs with a hardware security key, shelling out to the libfido2
// tools (fido2-token, fido2-assert) rather than linking cgo.
//
// This only works for a credential that was CREATED on the key. WhatsApp's
// phone app decides where a new passkey is created, so whether a security key
// can be chosen there is outside wacli's control.
type FIDO2 struct {
	// Device is the hidraw path of the key. Empty means "find one".
	Device string
	// AssertBin and TokenBin override the tool paths, for tests.
	AssertBin string
	TokenBin  string
	// RequirePIN asks for user verification (a PIN prompt on the terminal)
	// even when the challenge only asks for user presence.
	RequirePIN bool
}

func (f *FIDO2) Name() string { return "fido2 security key" }

func (f *FIDO2) assertBin() string {
	if f.AssertBin != "" {
		return f.AssertBin
	}
	return "fido2-assert"
}

func (f *FIDO2) tokenBin() string {
	if f.TokenBin != "" {
		return f.TokenBin
	}
	return "fido2-token"
}

// Devices lists the hidraw paths of attached FIDO2 tokens.
func (f *FIDO2) Devices(ctx context.Context) ([]string, error) {
	out, err := exec.CommandContext(ctx, f.tokenBin(), "-L").Output()
	if err != nil {
		return nil, fmt.Errorf("list FIDO2 tokens: %w", err)
	}
	var devices []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// Lines look like: /dev/hidraw3: vendor=0x1050, product=0x0407 (...)
		path, _, ok := strings.Cut(line, ":")
		if ok && strings.HasPrefix(path, "/dev/") {
			devices = append(devices, path)
		}
	}
	return devices, nil
}

func (f *FIDO2) device(ctx context.Context) (string, error) {
	if f.Device != "" {
		return f.Device, nil
	}
	devices, err := f.Devices(ctx)
	if err != nil {
		return "", err
	}
	switch len(devices) {
	case 0:
		return "", errors.New("no FIDO2 security key found; plug one in")
	case 1:
		return devices[0], nil
	default:
		return "", fmt.Errorf(
			"%d FIDO2 keys attached (%s); pick one with --passkey-device",
			len(devices), strings.Join(devices, ", "),
		)
	}
}

func (f *FIDO2) Assert(ctx context.Context, req AssertRequest) (*AssertResult, error) {
	device, err := f.device(ctx)
	if err != nil {
		return nil, err
	}

	// A discoverable (resident) credential would have to report which
	// credential it signed with, and fido2-assert's resident output gives a
	// user ID, not a credential ID. Sending an assertion with an empty
	// credential ID would fail server-side for no visible reason, so refuse
	// the case outright rather than guess.
	if len(req.CredentialIDs) == 0 {
		return nil, fmt.Errorf(
			"WhatsApp asked for a discoverable credential, which %s cannot identify: "+
				"fido2-assert reports no credential ID for resident keys",
			f.Name(),
		)
	}

	// Try the server's credentials in order. A key that does not hold a
	// credential fails the assertion, so we move on to the next.
	var lastErr error
	for _, credID := range req.CredentialIDs {
		res, err := f.assertOne(ctx, device, req, credID)
		if err == nil {
			return res, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, &ErrNoCredential{Backend: f.Name(), RPID: req.RPID, Asked: len(req.CredentialIDs)}
	}
	return nil, fmt.Errorf("fido2: no credential tried")
}

func (f *FIDO2) assertOne(ctx context.Context, device string, req AssertRequest, credID []byte) (*AssertResult, error) {
	var in bytes.Buffer
	enc := base64.StdEncoding
	fmt.Fprintf(&in, "%s\n", enc.EncodeToString(req.ClientDataHash))
	fmt.Fprintf(&in, "%s\n", req.RPID)
	fmt.Fprintf(&in, "%s\n", enc.EncodeToString(credID))

	args := []string{"-G"}
	if req.UserVerification == "required" || f.RequirePIN {
		args = append(args, "-v")
	} else {
		args = append(args, "-p")
	}
	args = append(args, device)

	cmd := exec.CommandContext(ctx, f.assertBin(), args...)
	cmd.Stdin = &in
	// A PIN prompt from fido2-assert goes straight to the terminal, never
	// through stdin, so the user answers it themselves; wacli only keeps
	// stderr for the error message.
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("fido2-assert: %w: %s", err, strings.TrimSpace(errOut.String()))
	}
	return parseAssertOutput(out.Bytes(), credID)
}

// parseAssertOutput reads fido2-assert's output blocks:
//
//  1. client data hash   2. relying party id
//  3. authenticator data 4. signature
//
// Only credentials named in the challenge are asserted, so the credential ID
// is the one passed in rather than anything parsed back.
func parseAssertOutput(out []byte, credID []byte) (*AssertResult, error) {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 4 {
		return nil, fmt.Errorf("fido2-assert returned %d lines, want at least 4", len(lines))
	}
	authData, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[2]))
	if err != nil {
		return nil, fmt.Errorf("decode authenticator data: %w", err)
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[3]))
	if err != nil {
		return nil, fmt.Errorf("decode signature: %w", err)
	}
	res := &AssertResult{
		// libfido2 hands back authenticator data wrapped in a CBOR byte
		// string; WebAuthn wants the bytes themselves.
		AuthenticatorData: unwrapCBORByteString(authData),
		Signature:         sig,
		CredentialID:      credID,
	}
	return res, nil
}

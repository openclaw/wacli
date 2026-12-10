package passkey

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Browser answers the challenge through a browser already signed in to
// WhatsApp Web, which is the only route for a passkey held in Google Password
// Manager or iCloud Keychain.
//
// Those keys are not exportable, but the browser can use them: Chrome reaches
// a Google Password Manager passkey directly or through the phone. WebAuthn
// binds an assertion to the page's origin, so the call has to be made from a
// web.whatsapp.com tab. wacli prints a snippet to run there and reads the
// result back.
//
// The browser builds its own client data, so the assertion carries
// ClientDataJSON and Respond forwards those bytes instead of its own.
type Browser struct {
	// Out receives the instructions and the snippet.
	Out io.Writer
	// In supplies the one line of JSON pasted back.
	In io.Reader
	// Events, when enabled, carries the handoff as NDJSON instead of prose
	// on Out, so --events stays machine-readable for external renderers.
	Events EventSink
}

// EventSink is the subset of the NDJSON lifecycle writer this package needs.
type EventSink interface {
	Enabled() bool
	Emit(event string, data map[string]any) error
}

func (b *Browser) Name() string { return "browser bridge" }

func (b *Browser) Assert(ctx context.Context, req AssertRequest) (*AssertResult, error) {
	if b.In == nil || (b.Out == nil && !eventsEnabled(b.Events)) {
		return nil, fmt.Errorf("browser bridge has no terminal attached")
	}
	snippet, err := b.snippet(req)
	if err != nil {
		return nil, err
	}

	if eventsEnabled(b.Events) {
		// One structured event carries everything a renderer needs to put
		// the handoff in front of the user and collect the answer.
		if err := b.Events.Emit("passkey_handoff", map[string]any{
			"origin":  DefaultOrigin,
			"rp_id":   req.RPID,
			"snippet": snippet,
			"prompt":  "Run the snippet in a web.whatsapp.com console, then paste the line it prints.",
		}); err != nil {
			return nil, fmt.Errorf("emit passkey handoff: %w", err)
		}
	} else {
		fmt.Fprintf(b.Out, "\nWhatsApp is asking for a passkey, which lives in your browser's password manager.\n")
		fmt.Fprintf(b.Out, "1. Open a tab on https://web.whatsapp.com (stay signed in on your first number).\n")
		fmt.Fprintf(b.Out, "2. Open DevTools (F12) > Console, paste this, and press Enter:\n\n")
		fmt.Fprintf(b.Out, "%s\n\n", snippet)
		fmt.Fprintf(b.Out, "3. Approve the passkey prompt, then paste the single line it printed here and press Enter:\n")
	}

	line, err := readLine(ctx, b.In)
	if err != nil {
		return nil, err
	}
	return parseBrowserAssertion(line)
}

// snippet builds the navigator.credentials.get call for this challenge. It
// prints one line of JSON, so it can be pasted straight back.
func (b *Browser) snippet(req AssertRequest) (string, error) {
	opts := map[string]any{
		"challenge": base64.RawURLEncoding.EncodeToString(req.Challenge),
		"rpId":      req.RPID,
	}
	if req.UserVerification != "" {
		opts["userVerification"] = req.UserVerification
	}
	creds := make([]map[string]any, 0, len(req.CredentialIDs))
	for _, id := range req.CredentialIDs {
		creds = append(creds, map[string]any{
			"id":   base64.RawURLEncoding.EncodeToString(id),
			"type": "public-key",
		})
	}
	opts["allowCredentials"] = creds

	raw, err := json.Marshal(opts)
	if err != nil {
		return "", fmt.Errorf("marshal passkey options: %w", err)
	}

	// b64u/ub64 convert between the browser's ArrayBuffers and the base64url
	// strings this bridge exchanges.
	return fmt.Sprintf(`(async()=>{const b64u=b=>btoa(String.fromCharCode(...new Uint8Array(b))).replace(/\+/g,'-').replace(/\//g,'_').replace(/=+$/,'');`+
		`const ub64=s=>Uint8Array.from(atob(s.replace(/-/g,'+').replace(/_/g,'/')),c=>c.charCodeAt(0));`+
		`const o=%s;o.challenge=ub64(o.challenge);o.allowCredentials=(o.allowCredentials||[]).map(c=>({...c,id:ub64(c.id)}));`+
		`const c=await navigator.credentials.get({publicKey:o});`+
		`console.log(JSON.stringify({id:c.id,rawId:b64u(c.rawId),clientDataJSON:b64u(c.response.clientDataJSON),`+
		`authenticatorData:b64u(c.response.authenticatorData),signature:b64u(c.response.signature),`+
		`userHandle:c.response.userHandle?b64u(c.response.userHandle):null}));})()`, raw), nil
}

// eventsEnabled reports whether structured events should carry the handoff.
// A nil sink, or one that is switched off, means prose on Out.
func eventsEnabled(sink EventSink) bool {
	return sink != nil && sink.Enabled()
}

// browserAssertion is the shape the snippet prints.
type browserAssertion struct {
	ID                string  `json:"id"`
	RawID             string  `json:"rawId"`
	ClientDataJSON    string  `json:"clientDataJSON"`
	AuthenticatorData string  `json:"authenticatorData"`
	Signature         string  `json:"signature"`
	UserHandle        *string `json:"userHandle"`
}

func parseBrowserAssertion(line string) (*AssertResult, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil, fmt.Errorf("nothing pasted back from the browser")
	}
	var ba browserAssertion
	if err := json.Unmarshal([]byte(line), &ba); err != nil {
		return nil, fmt.Errorf("that is not the JSON line the snippet printed: %w", err)
	}

	res := &AssertResult{}
	type field struct {
		name string
		val  string
		dst  *[]byte
	}
	fields := []field{
		{"rawId", ba.RawID, &res.CredentialID},
		{"clientDataJSON", ba.ClientDataJSON, &res.ClientDataJSON},
		{"authenticatorData", ba.AuthenticatorData, &res.AuthenticatorData},
		{"signature", ba.Signature, &res.Signature},
	}
	for _, f := range fields {
		if f.val == "" {
			return nil, fmt.Errorf("the pasted assertion has no %s", f.name)
		}
		decoded, err := decodeB64Any(f.val)
		if err != nil {
			return nil, fmt.Errorf("decode %s: %w", f.name, err)
		}
		*f.dst = decoded
	}
	if ba.UserHandle != nil && *ba.UserHandle != "" {
		if decoded, err := decodeB64Any(*ba.UserHandle); err == nil {
			res.UserHandle = decoded
		}
	}
	return res, nil
}

// decodeB64Any accepts base64url with or without padding, and plain base64,
// because what reaches the clipboard varies by browser and console.
func decodeB64Any(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{
		base64.RawURLEncoding,
		base64.URLEncoding,
		base64.RawStdEncoding,
		base64.StdEncoding,
	} {
		if out, err := enc.DecodeString(s); err == nil {
			return out, nil
		}
	}
	return nil, fmt.Errorf("not valid base64")
}

// readLine reads one line, giving up if the context is cancelled.
func readLine(ctx context.Context, r io.Reader) (string, error) {
	type result struct {
		line string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		scanner := bufio.NewScanner(r)
		// An assertion line is a few hundred bytes; allow plenty.
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		if scanner.Scan() {
			ch <- result{line: scanner.Text()}
			return
		}
		if err := scanner.Err(); err != nil {
			ch <- result{err: fmt.Errorf("read assertion: %w", err)}
			return
		}
		ch <- result{err: fmt.Errorf("input ended before an assertion was pasted")}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-ch:
		return res.line, res.err
	}
}

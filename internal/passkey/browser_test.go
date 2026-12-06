package passkey

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"go.mau.fi/util/jsonbytes"
	"go.mau.fi/whatsmeow/types"
)

// fakeBrowserAssertion mimics what Chrome returns from
// navigator.credentials.get: client data the browser built itself, and a
// signature over authenticatorData || SHA-256(clientDataJSON).
func fakeBrowserAssertion(t *testing.T, challenge []byte, rpID, origin string, credID []byte) (string, *ecdsa.PublicKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	clientData, err := json.Marshal(map[string]any{
		"type":        "webauthn.get",
		"challenge":   base64.RawURLEncoding.EncodeToString(challenge),
		"origin":      origin,
		"crossOrigin": false,
	})
	if err != nil {
		t.Fatalf("marshal client data: %v", err)
	}
	authData := buildAuthenticatorData(rpID, 7, true)
	clientDataHash := sha256.Sum256(clientData)
	digest := sha256.Sum256(append(slices.Clone(authData), clientDataHash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	b64 := base64.RawURLEncoding.EncodeToString
	line, err := json.Marshal(map[string]any{
		"id":                b64(credID),
		"rawId":             b64(credID),
		"clientDataJSON":    b64(clientData),
		"authenticatorData": b64(authData),
		"signature":         b64(sig),
		"userHandle":        b64([]byte("user-handle")),
	})
	if err != nil {
		t.Fatalf("marshal line: %v", err)
	}
	return string(line), &key.PublicKey
}

func TestBrowserBridgeForwardsBrowserClientData(t *testing.T) {
	challenge := []byte("whatsapp-passkey-challenge-bytes")
	credID := []byte("gpm-credential-id")
	line, pub := fakeBrowserAssertion(t, challenge, "web.whatsapp.com", DefaultOrigin, credID)

	var out bytes.Buffer
	bridge := &Browser{Out: &out, In: strings.NewReader(line + "\n")}

	resp, err := Respond(context.Background(), bridge, &types.WebAuthnPublicKey{
		Challenge:        jsonbytes.UnpaddedURLBytes(challenge),
		RelyingPartID:    "web.whatsapp.com",
		UserVerification: "preferred",
		AllowCredentials: []types.AllowedCredential{{
			ID:   jsonbytes.UnpaddedURLBytes(credID),
			Type: "public-key",
		}},
	}, "")
	if err != nil {
		t.Fatalf("Respond: %v", err)
	}

	// The browser's own client data must be forwarded untouched: it is what
	// was signed, so rebuilding it here would invalidate the signature.
	var cd map[string]any
	if err := json.Unmarshal([]byte(resp.Response.ClientDataJSON), &cd); err != nil {
		t.Fatalf("unmarshal forwarded client data: %v", err)
	}
	if cd["origin"] != DefaultOrigin {
		t.Errorf("origin = %v, want %s", cd["origin"], DefaultOrigin)
	}

	clientDataHash := sha256.Sum256([]byte(resp.Response.ClientDataJSON))
	signed := append(slices.Clone([]byte(resp.Response.AuthenticatorData)), clientDataHash[:]...)
	digest := sha256.Sum256(signed)
	if !ecdsa.VerifyASN1(pub, digest[:], []byte(resp.Response.Signature)) {
		t.Fatal("forwarded assertion does not verify")
	}
	if !slices.Equal(resp.RawID, credID) {
		t.Error("credential id not carried through")
	}

	// The instructions have to name the page, or the snippet gets run on the
	// wrong origin and the assertion is useless.
	if !strings.Contains(out.String(), "web.whatsapp.com") {
		t.Error("instructions do not mention web.whatsapp.com")
	}
	if !strings.Contains(out.String(), "navigator.credentials.get") {
		t.Error("snippet missing from the instructions")
	}
}

func TestBrowserBridgeRejectsWrongChallenge(t *testing.T) {
	credID := []byte("gpm-credential-id")
	line, _ := fakeBrowserAssertion(t, []byte("an-older-challenge-entirely-xx"), "web.whatsapp.com", DefaultOrigin, credID)

	var out bytes.Buffer
	bridge := &Browser{Out: &out, In: strings.NewReader(line + "\n")}

	_, err := Respond(context.Background(), bridge, &types.WebAuthnPublicKey{
		Challenge:     jsonbytes.UnpaddedURLBytes([]byte("the-current-challenge-aaaaaaaaaa")),
		RelyingPartID: "web.whatsapp.com",
		AllowCredentials: []types.AllowedCredential{{
			ID: jsonbytes.UnpaddedURLBytes(credID),
		}},
	}, "")
	if err == nil {
		t.Fatal("a replayed assertion should be refused")
	}
	if !strings.Contains(err.Error(), "different challenge") {
		t.Errorf("error = %v, want it to name the challenge mismatch", err)
	}
}

func TestBrowserSnippetCarriesChallengeAndCredentials(t *testing.T) {
	bridge := &Browser{}
	challenge := []byte{0x00, 0x01, 0xfe, 0xff}
	credID := []byte("cred-1")
	snippet, err := bridge.snippet(AssertRequest{
		RPID:             "web.whatsapp.com",
		Challenge:        challenge,
		CredentialIDs:    [][]byte{credID},
		UserVerification: "required",
	})
	if err != nil {
		t.Fatalf("snippet: %v", err)
	}
	for _, want := range []string{
		base64.RawURLEncoding.EncodeToString(challenge),
		base64.RawURLEncoding.EncodeToString(credID),
		`"rpId":"web.whatsapp.com"`,
		`"userVerification":"required"`,
	} {
		if !strings.Contains(snippet, want) {
			t.Errorf("snippet is missing %s", want)
		}
	}
}

func TestParseBrowserAssertionErrors(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "   ", "nothing pasted"},
		{"not json", "console output", "not the JSON line"},
		{"missing signature", `{"rawId":"AAAA","clientDataJSON":"AAAA","authenticatorData":"AAAA"}`, "no signature"},
		{"missing rawId", `{"clientDataJSON":"AAAA","authenticatorData":"AAAA","signature":"AAAA"}`, "no rawId"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseBrowserAssertion(tc.in)
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestDecodeB64Any(t *testing.T) {
	payload := []byte{0xfb, 0xff, 0x00, 0x10}
	for _, enc := range []*base64.Encoding{
		base64.RawURLEncoding,
		base64.URLEncoding,
		base64.RawStdEncoding,
		base64.StdEncoding,
	} {
		got, err := decodeB64Any(enc.EncodeToString(payload))
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		if !slices.Equal(got, payload) {
			t.Errorf("got %x, want %x", got, payload)
		}
	}
	if _, err := decodeB64Any("not base64 !!"); err == nil {
		t.Error("expected an error for invalid base64")
	}
}

func TestReadLineHonoursContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	blocked, _ := (&Browser{}).snippet(AssertRequest{Challenge: []byte("x")})
	_ = blocked
	if _, err := readLine(ctx, strings.NewReader("")); err == nil {
		t.Fatal("expected the cancelled context to abort the read")
	}
}

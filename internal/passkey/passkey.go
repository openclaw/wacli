// Package passkey turns a WhatsApp passkey challenge into a WebAuthn
// assertion, so `wacli auth` can complete second-stage linking.
//
// whatsmeow implements the WhatsApp side of the flow (pair-passkey.go) but
// leaves the WebAuthn part to the application: it emits a challenge and
// expects a signed assertion back. This package produces that assertion from
// an authenticator that holds the credential's private key.
//
// IMPORTANT LIMITATION: WebAuthn private keys never leave the authenticator
// that created them. This package can only sign with a credential whose key
// material something on this machine can use. The supported route is a browser
// (Browser), which can use a passkey in Google Password Manager or iCloud
// Keychain. A passkey held only in the phone's keystore cannot be used here.
// See docs/passkey.md.
package passkey

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"go.mau.fi/util/jsonbytes"
	"go.mau.fi/whatsmeow/types"
)

// DefaultOrigin is the WebAuthn origin wacli claims when signing. WhatsApp's
// relying party checks this server-side; linked-device passkeys are registered
// by the web client, so that origin is the only plausible default.
const DefaultOrigin = "https://web.whatsapp.com"

// Authenticator signs a WebAuthn assertion over the given client data hash.
//
// rpID and credentialIDs come from the server's challenge. An implementation
// must pick a credential it actually holds, or return an error.
type Authenticator interface {
	// Name identifies the backend in log and error messages.
	Name() string
	// Assert returns the raw authenticator data, the signature, and the
	// credential ID that signed, or an error.
	Assert(ctx context.Context, req AssertRequest) (*AssertResult, error)
}

// AssertRequest is a single assertion request put to an Authenticator.
type AssertRequest struct {
	RPID           string
	ClientDataHash []byte
	// Challenge is the raw server challenge. An authenticator that builds
	// its own client data (a browser) needs this rather than the hash.
	Challenge []byte
	// CredentialIDs is the server's allowCredentials list, in its order of
	// preference. Empty means any resident credential for RPID will do.
	CredentialIDs [][]byte
	// UserVerification mirrors the challenge's userVerification field
	// ("required", "preferred" or "discouraged").
	UserVerification string
}

// AssertResult is what an Authenticator signed.
type AssertResult struct {
	// AuthenticatorData is the raw WebAuthn authenticator data.
	AuthenticatorData []byte
	Signature         []byte
	CredentialID      []byte
	// UserHandle is optional; nil when the credential is not resident.
	UserHandle []byte
	// ClientDataJSON is set only by an authenticator that built its own
	// client data instead of signing the hash it was given. Respond then
	// forwards these bytes, because they are what was signed.
	ClientDataJSON []byte
}

// ClientData is the WebAuthn client data wacli signs over. Field order matters
// only for readability; the hash is taken over the exact bytes we marshal, and
// those same bytes go to the server, so the relying party rehashes what we
// signed.
type ClientData struct {
	Type        string `json:"type"`
	Challenge   string `json:"challenge"`
	Origin      string `json:"origin"`
	CrossOrigin bool   `json:"crossOrigin"`
}

// BuildClientData returns the clientDataJSON bytes and their SHA-256 hash for
// a "webauthn.get" assertion over the given challenge.
func BuildClientData(challenge []byte, origin string) ([]byte, [32]byte, error) {
	if len(challenge) == 0 {
		return nil, [32]byte{}, fmt.Errorf("passkey challenge is empty")
	}
	if origin == "" {
		origin = DefaultOrigin
	}
	cd := ClientData{
		Type:        "webauthn.get",
		Challenge:   base64.RawURLEncoding.EncodeToString(challenge),
		Origin:      origin,
		CrossOrigin: false,
	}
	raw, err := json.Marshal(cd)
	if err != nil {
		return nil, [32]byte{}, fmt.Errorf("marshal client data: %w", err)
	}
	return raw, sha256.Sum256(raw), nil
}

// Respond turns a server challenge into the response whatsmeow sends back via
// Client.SendPasskeyResponse.
func Respond(ctx context.Context, auth Authenticator, pub *types.WebAuthnPublicKey) (*types.WebAuthnResponse, error) {
	if auth == nil {
		return nil, fmt.Errorf("no passkey authenticator configured")
	}
	if pub == nil {
		return nil, fmt.Errorf("passkey challenge is missing")
	}
	clientDataJSON, clientDataHash, err := BuildClientData(pub.Challenge, DefaultOrigin)
	if err != nil {
		return nil, err
	}

	credIDs := make([][]byte, 0, len(pub.AllowCredentials))
	for _, cred := range pub.AllowCredentials {
		credIDs = append(credIDs, cred.ID)
	}

	res, err := auth.Assert(ctx, AssertRequest{
		RPID:             pub.RelyingPartID,
		ClientDataHash:   clientDataHash[:],
		Challenge:        pub.Challenge,
		CredentialIDs:    credIDs,
		UserVerification: pub.UserVerification,
	})
	if err != nil {
		return nil, err
	}
	if len(res.AuthenticatorData) == 0 || len(res.Signature) == 0 {
		return nil, fmt.Errorf("%s returned an empty assertion", auth.Name())
	}

	// A browser signs over client data it built itself. Forward those exact
	// bytes, after checking they answer this challenge and no other.
	if len(res.ClientDataJSON) > 0 {
		if err := verifyClientData(res.ClientDataJSON, pub.Challenge); err != nil {
			return nil, fmt.Errorf("%s returned unusable client data: %w", auth.Name(), err)
		}
		clientDataJSON = res.ClientDataJSON
	}

	resp := &types.WebAuthnResponse{
		ID:    base64.RawURLEncoding.EncodeToString(res.CredentialID),
		RawID: res.CredentialID,
		Type:  "public-key",
		Response: types.WebAuthnResponseData{
			ClientDataJSON:    clientDataJSON,
			AuthenticatorData: res.AuthenticatorData,
			Signature:         res.Signature,
		},
	}
	if len(res.UserHandle) > 0 {
		handle := jsonbytes.UnpaddedURLBytes(res.UserHandle)
		resp.Response.UserHandle = &handle
	}
	return resp, nil
}

// verifyClientData checks that externally built client data is an assertion
// over the expected challenge. Without this, a stale or replayed blob would be
// forwarded to WhatsApp and fail server-side with no clue why.
func verifyClientData(raw, challenge []byte) error {
	var cd ClientData
	if err := json.Unmarshal(raw, &cd); err != nil {
		return fmt.Errorf("not valid JSON: %w", err)
	}
	if cd.Type != "webauthn.get" {
		return fmt.Errorf("type is %q, want webauthn.get", cd.Type)
	}
	want := base64.RawURLEncoding.EncodeToString(challenge)
	got := strings.TrimRight(cd.Challenge, "=")
	if got != want {
		return fmt.Errorf("answers a different challenge")
	}
	return nil
}

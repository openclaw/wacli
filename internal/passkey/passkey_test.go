package passkey

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"go.mau.fi/util/jsonbytes"
	"go.mau.fi/whatsmeow/types"
)

func TestBuildClientData(t *testing.T) {
	challenge := []byte{0x01, 0x02, 0x03, 0xff, 0xfe}
	raw, hash, err := BuildClientData(challenge, "")
	if err != nil {
		t.Fatalf("BuildClientData: %v", err)
	}

	var cd ClientData
	if err := json.Unmarshal(raw, &cd); err != nil {
		t.Fatalf("unmarshal client data: %v", err)
	}
	if cd.Type != "webauthn.get" {
		t.Errorf("type = %q, want webauthn.get", cd.Type)
	}
	if cd.Origin != DefaultOrigin {
		t.Errorf("origin = %q, want %q", cd.Origin, DefaultOrigin)
	}
	if cd.CrossOrigin {
		t.Error("crossOrigin should be false")
	}
	// The challenge must be base64url without padding, per WebAuthn.
	if want := base64.RawURLEncoding.EncodeToString(challenge); cd.Challenge != want {
		t.Errorf("challenge = %q, want %q", cd.Challenge, want)
	}
	// The hash must be over the exact bytes sent to the server, or the
	// relying party's rehash will not match our signature.
	if got := sha256.Sum256(raw); got != hash {
		t.Error("returned hash is not the hash of the returned bytes")
	}
}

func TestBuildClientDataRejectsEmptyChallenge(t *testing.T) {
	if _, _, err := BuildClientData(nil, ""); err == nil {
		t.Fatal("expected an error for an empty challenge")
	}
}

// TestRespondProducesVerifiableAssertion is the real check: it drives the
// whole path with the software authenticator and then verifies the signature
// exactly as a WebAuthn relying party would.
func TestRespondProducesVerifiableAssertion(t *testing.T) {
	soft := &Soft{Path: filepath.Join(t.TempDir(), "passkey.json")}
	cred, err := soft.Load("web.whatsapp.com")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	challenge := []byte("a-whatsapp-passkey-challenge-000")
	pub := &types.WebAuthnPublicKey{
		Challenge:        jsonbytes.UnpaddedURLBytes(challenge),
		RelyingPartID:    "web.whatsapp.com",
		UserVerification: "required",
		AllowCredentials: []types.AllowedCredential{{
			ID:   jsonbytes.UnpaddedURLBytes(cred.CredentialID),
			Type: "public-key",
		}},
	}

	resp, err := Respond(context.Background(), soft, pub, "")
	if err != nil {
		t.Fatalf("Respond: %v", err)
	}

	if resp.Type != "public-key" {
		t.Errorf("type = %q, want public-key", resp.Type)
	}
	if !slices.Equal(resp.RawID, cred.CredentialID) {
		t.Error("rawId does not match the signing credential")
	}
	if want := base64.RawURLEncoding.EncodeToString(cred.CredentialID); resp.ID != want {
		t.Errorf("id = %q, want %q", resp.ID, want)
	}
	if resp.Response.UserHandle == nil {
		t.Error("user handle missing for a resident credential")
	}

	authData := []byte(resp.Response.AuthenticatorData)
	if len(authData) != 37 {
		t.Fatalf("authenticator data is %d bytes, want 37", len(authData))
	}
	if rpHash := RPIDHash("web.whatsapp.com"); !slices.Equal(authData[:32], rpHash[:]) {
		t.Error("authenticator data does not start with the rpId hash")
	}
	if flags := authData[32]; flags&0x01 == 0 || flags&0x04 == 0 {
		t.Errorf("flags = %#x, want user-present and user-verified bits", flags)
	}

	// Verify as the relying party does: signature over
	// authenticatorData || SHA-256(clientDataJSON).
	clientDataHash := sha256.Sum256([]byte(resp.Response.ClientDataJSON))
	signed := append(slices.Clone(authData), clientDataHash[:]...)
	digest := sha256.Sum256(signed)
	if !ecdsa.VerifyASN1(&cred.key.PublicKey, digest[:], []byte(resp.Response.Signature)) {
		t.Fatal("assertion signature does not verify")
	}

	// And the challenge the server sent must be the one we echoed back.
	var cd ClientData
	if err := json.Unmarshal([]byte(resp.Response.ClientDataJSON), &cd); err != nil {
		t.Fatalf("unmarshal client data: %v", err)
	}
	if want := base64.RawURLEncoding.EncodeToString(challenge); cd.Challenge != want {
		t.Errorf("echoed challenge = %q, want %q", cd.Challenge, want)
	}
}

func TestSoftRefusesUnknownCredential(t *testing.T) {
	soft := &Soft{Path: filepath.Join(t.TempDir(), "passkey.json")}
	pub := &types.WebAuthnPublicKey{
		Challenge:     jsonbytes.UnpaddedURLBytes("challenge"),
		RelyingPartID: "web.whatsapp.com",
		AllowCredentials: []types.AllowedCredential{{
			ID:   jsonbytes.UnpaddedURLBytes([]byte("a-credential-held-by-a-phone")),
			Type: "public-key",
		}},
	}
	_, err := Respond(context.Background(), soft, pub, "")
	if err == nil {
		t.Fatal("expected a refusal for a credential we do not hold")
	}
	var noCred *ErrNoCredential
	if !asErrNoCredential(err, &noCred) {
		t.Fatalf("error = %v, want ErrNoCredential", err)
	}
}

// TestSoftKeyPersists checks a second run reuses the same credential, so a
// relying party's registration stays valid.
func TestSoftKeyPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "passkey.json")
	first, err := (&Soft{Path: path}).Load("web.whatsapp.com")
	if err != nil {
		t.Fatalf("first Load: %v", err)
	}
	second, err := (&Soft{Path: path}).Load("web.whatsapp.com")
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if !slices.Equal(first.CredentialID, second.CredentialID) {
		t.Error("credential id changed between runs")
	}
	if first.key.D.Cmp(second.key.D) != 0 {
		t.Error("private key changed between runs")
	}
}

func TestSoftSignCountIncrements(t *testing.T) {
	soft := &Soft{Path: filepath.Join(t.TempDir(), "passkey.json")}
	req := AssertRequest{RPID: "web.whatsapp.com", ClientDataHash: make([]byte, 32)}
	first, err := soft.Assert(context.Background(), req)
	if err != nil {
		t.Fatalf("first Assert: %v", err)
	}
	second, err := soft.Assert(context.Background(), req)
	if err != nil {
		t.Fatalf("second Assert: %v", err)
	}
	if slices.Equal(first.AuthenticatorData[33:], second.AuthenticatorData[33:]) {
		t.Error("signature counter did not advance")
	}
}

func TestUnwrapCBORByteString(t *testing.T) {
	payload := make([]byte, 37)
	for i := range payload {
		payload[i] = byte(i)
	}
	cases := []struct {
		name string
		in   []byte
		want []byte
	}{
		{"raw authdata is untouched", payload, payload},
		{"short header", append([]byte{0x40 | 5}, payload[:5]...), payload[:5]},
		{"one byte length", append([]byte{0x58, 37}, payload...), payload},
		{"two byte length", append([]byte{0x59, 0x00, 37}, payload...), payload},
		{"length mismatch left alone", []byte{0x58, 99, 0x01}, []byte{0x58, 99, 0x01}},
		{"empty", nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := unwrapCBORByteString(tc.in); !slices.Equal(got, tc.want) {
				t.Errorf("got %x, want %x", got, tc.want)
			}
		})
	}
}

func TestParseAssertOutput(t *testing.T) {
	authData := make([]byte, 37)
	authData[32] = 0x05
	sig := []byte("signature-bytes")
	credID := []byte("credential-id")
	std := base64.StdEncoding
	out := "deadbeef\n" + "web.whatsapp.com\n" +
		std.EncodeToString(append([]byte{0x58, 37}, authData...)) + "\n" +
		std.EncodeToString(sig) + "\n"

	res, err := parseAssertOutput([]byte(out), credID, false)
	if err != nil {
		t.Fatalf("parseAssertOutput: %v", err)
	}
	if !slices.Equal(res.AuthenticatorData, authData) {
		t.Error("CBOR wrapper was not stripped from authenticator data")
	}
	if !slices.Equal(res.Signature, sig) {
		t.Error("signature mismatch")
	}
	if !slices.Equal(res.CredentialID, credID) {
		t.Error("credential id mismatch")
	}
}

func TestParseAssertOutputTooShort(t *testing.T) {
	if _, err := parseAssertOutput([]byte("one\ntwo\n"), nil, false); err == nil {
		t.Fatal("expected an error for truncated output")
	}
}

func asErrNoCredential(err error, target **ErrNoCredential) bool {
	for err != nil {
		if e, ok := err.(*ErrNoCredential); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

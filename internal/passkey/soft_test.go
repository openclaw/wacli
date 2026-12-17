package passkey

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"

	"github.com/openclaw/wacli/internal/fsutil"
	"slices"
	"sync"
)

// Soft is a software WebAuthn authenticator used only by this package's
// tests: an ES256 key kept in a file. It makes the assertion assembly
// verifiable without hardware or a browser.
//
// It is not a CLI mode. WhatsApp offers no way to register a credential
// against it, so as a public backend it could only create a secret file and
// then fail the allow-list check.
type Soft struct {
	// Path is the key file. Created on first use.
	Path string

	mu   sync.Mutex
	cred *softCredential
}

type softCredential struct {
	CredentialID []byte `json:"credential_id"`
	PrivateKeyD  []byte `json:"private_key_d"`
	UserHandle   []byte `json:"user_handle,omitempty"`
	RPID         string `json:"rp_id,omitempty"`
	SignCount    uint32 `json:"sign_count"`

	key *ecdsa.PrivateKey `json:"-"`
}

func (s *Soft) Name() string { return "software authenticator" }

// Load reads the credential, creating one for rpID if the file is absent.
func (s *Soft) Load(rpID string) (*softCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cred != nil {
		return s.cred, nil
	}
	if s.Path == "" {
		return nil, fmt.Errorf("software authenticator has no key path")
	}

	raw, err := os.ReadFile(s.Path)
	switch {
	case err == nil:
		// A file restored or copied with loose permissions would leave the
		// private scalar readable by other local users, so narrow it before
		// it is used to sign anything.
		if err := narrowToOwner(s.Path); err != nil {
			return nil, err
		}
		var cred softCredential
		if err := json.Unmarshal(raw, &cred); err != nil {
			return nil, fmt.Errorf("parse passkey file %s: %w", s.Path, err)
		}
		key, err := parseECDSAKey(cred.PrivateKeyD)
		if err != nil {
			return nil, fmt.Errorf("parse passkey private key: %w", err)
		}
		cred.key = key
		s.cred = &cred
		return s.cred, nil
	case os.IsNotExist(err):
		cred, err := newSoftCredential(rpID)
		if err != nil {
			return nil, err
		}
		if err := s.save(cred); err != nil {
			return nil, err
		}
		s.cred = cred
		return s.cred, nil
	default:
		return nil, fmt.Errorf("read passkey file %s: %w", s.Path, err)
	}
}

func newSoftCredential(rpID string) (*softCredential, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate passkey: %w", err)
	}
	credID := make([]byte, 32)
	if _, err := rand.Read(credID); err != nil {
		return nil, fmt.Errorf("generate credential id: %w", err)
	}
	userHandle := make([]byte, 16)
	if _, err := rand.Read(userHandle); err != nil {
		return nil, fmt.Errorf("generate user handle: %w", err)
	}
	return &softCredential{
		CredentialID: credID,
		PrivateKeyD:  key.D.Bytes(),
		UserHandle:   userHandle,
		RPID:         rpID,
		key:          key,
	}, nil
}

func parseECDSAKey(d []byte) (*ecdsa.PrivateKey, error) {
	if len(d) == 0 {
		return nil, fmt.Errorf("empty private scalar")
	}
	curve := elliptic.P256()
	key := &ecdsa.PrivateKey{PublicKey: ecdsa.PublicKey{Curve: curve}}
	key.D = new(big.Int).SetBytes(d)
	key.X, key.Y = curve.ScalarBaseMult(d)
	return key, nil
}

func (s *Soft) save(cred *softCredential) error {
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return fmt.Errorf("create passkey directory: %w", err)
	}
	raw, err := json.MarshalIndent(cred, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal passkey: %w", err)
	}
	// WritePrivateFile chmods an existing file; os.WriteFile would keep a
	// permissive mode it was given earlier.
	if err := fsutil.WritePrivateFile(s.Path, raw); err != nil {
		return fmt.Errorf("write passkey file %s: %w", s.Path, err)
	}
	return nil
}

// PublicKeyCredentialID is the credential ID a relying party would register.
func (s *Soft) PublicKeyCredentialID(rpID string) (string, error) {
	cred, err := s.Load(rpID)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(cred.CredentialID), nil
}

func (s *Soft) Assert(ctx context.Context, req AssertRequest) (*AssertResult, error) {
	cred, err := s.Load(req.RPID)
	if err != nil {
		return nil, err
	}
	if len(req.CredentialIDs) > 0 {
		if !slices.ContainsFunc(req.CredentialIDs, func(id []byte) bool {
			return slices.Equal(id, cred.CredentialID)
		}) {
			return nil, &ErrNoCredential{
				Backend: s.Name(),
				RPID:    req.RPID,
				Asked:   len(req.CredentialIDs),
			}
		}
	}

	s.mu.Lock()
	cred.SignCount++
	count := cred.SignCount
	s.mu.Unlock()

	authData := buildAuthenticatorData(req.RPID, count, true)
	signed := append(slices.Clone(authData), req.ClientDataHash...)
	digest := sha256.Sum256(signed)
	sig, err := ecdsa.SignASN1(rand.Reader, cred.key, digest[:])
	if err != nil {
		return nil, fmt.Errorf("sign assertion: %w", err)
	}

	s.mu.Lock()
	saveErr := s.save(cred)
	s.mu.Unlock()
	if saveErr != nil {
		return nil, saveErr
	}

	return &AssertResult{
		AuthenticatorData: authData,
		Signature:         sig,
		CredentialID:      cred.CredentialID,
		UserHandle:        cred.UserHandle,
	}, nil
}

// narrowToOwner makes a key file readable only by its owner.
func narrowToOwner(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat passkey file %s: %w", path, err)
	}
	if info.Mode().Perm()&0o077 == 0 {
		return nil
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf(
			"passkey file %s is readable by other users (%#o) and could not be narrowed: %w",
			path, info.Mode().Perm(), err,
		)
	}
	return nil
}

// buildAuthenticatorData assembles rpIdHash || flags || signCount.
// Flags: bit 0 user present, bit 2 user verified.
func buildAuthenticatorData(rpID string, signCount uint32, userVerified bool) []byte {
	hash := RPIDHash(rpID)
	out := make([]byte, 0, 37)
	out = append(out, hash[:]...)
	flags := byte(0x01)
	if userVerified {
		flags |= 0x04
	}
	out = append(out, flags)
	out = binary.BigEndian.AppendUint32(out, signCount)
	return out
}

// RPIDHash is the SHA-256 of the relying party ID, the first 32 bytes of
// authenticator data.
func RPIDHash(rpID string) [32]byte {
	return sha256.Sum256([]byte(rpID))
}

// ErrNoCredential reports that the authenticator holds none of the credentials
// the server asked for. It is the expected failure for a passkey that lives on
// a phone or in a browser's password manager.
type ErrNoCredential struct {
	Backend string
	RPID    string
	Asked   int
}

func (e *ErrNoCredential) Error() string {
	return fmt.Sprintf(
		"%s holds none of the %d credential(s) WhatsApp asked for (relying party %q); "+
			"the passkey's private key is not on this machine",
		e.Backend, e.Asked, e.RPID,
	)
}

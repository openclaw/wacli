package guard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Mode is the write mode the user chose for outbound actions.
type Mode string

const (
	// Off refuses every outbound action. It is the default.
	Off Mode = "off"
	// Ask shows each outbound action to the user and runs it only on a yes.
	Ask Mode = "ask"
	// On runs outbound actions without asking, until the optional expiry.
	On Mode = "on"
)

// ParseMode accepts off|ask|on and the aliases read-only/no/false and yes/true.
func ParseMode(s string) (Mode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "off", "read-only", "readonly", "no", "false", "0":
		return Off, nil
	case "ask":
		return Ask, nil
	case "on", "yes", "true", "1":
		return On, nil
	}
	return "", fmt.Errorf("unknown write mode %q: use off, ask or on", s)
}

// State is a saved mode and when it ends (zero: never).
type State struct {
	Mode  Mode      `json:"mode"`
	Until time.Time `json:"-"`
	// Protected is true only when no other process of this user can rewrite
	// the mode. No store qualifies yet.
	Protected bool `json:"protected"`
}

// MarshalJSON leaves "until" out for a mode without an end.
func (s State) MarshalJSON() ([]byte, error) {
	type out struct {
		Mode      Mode   `json:"mode"`
		Until     string `json:"until,omitempty"`
		Protected bool   `json:"protected"`
	}
	o := out{Mode: s.Mode, Protected: s.Protected}
	if !s.Until.IsZero() {
		o.Until = s.Until.UTC().Format(time.RFC3339)
	}
	return json.Marshal(o)
}

func encodeState(m Mode, until time.Time) string {
	if until.IsZero() {
		return string(m)
	}
	return string(m) + "|" + strconv.FormatInt(until.Unix(), 10)
}

func decodeState(raw string, now time.Time) (Mode, time.Time) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Off, time.Time{}
	}
	modeText, untilText, hasUntil := strings.Cut(raw, "|")
	m, err := ParseMode(modeText)
	if err != nil {
		return Off, time.Time{}
	}
	if !hasUntil {
		return m, time.Time{}
	}
	secs, err := strconv.ParseInt(untilText, 10, 64)
	if err != nil {
		return Off, time.Time{}
	}
	until := time.Unix(secs, 0)
	if !now.Before(until) {
		return Off, time.Time{}
	}
	return m, until
}

// modeStore persists the raw mode value.
type modeStore interface {
	get() (string, error)
	set(value string) error
	del() error
	protected() bool
}

const (
	keychainService = "better-wa-cli"
	keychainAccount = "write-mode"
	securityPath    = "/usr/bin/security"
)

type keychainStore struct{}

// protected is false: the item is created through /usr/bin/security, so any
// process of this user can rewrite it. It becomes true once the item is bound
// to the wacli binary or to user presence (see FORK.md, threat model).
func (keychainStore) protected() bool { return false }

func (keychainStore) get() (string, error) {
	cmd := exec.Command(securityPath, "find-generic-password", "-s", keychainService, "-a", keychainAccount, "-w")
	outBytes, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 44 {
			return "", nil
		}
		return "", fmt.Errorf("read write mode from Keychain: %w", err)
	}
	return strings.TrimSpace(string(outBytes)), nil
}

func (keychainStore) set(value string) error {
	cmd := exec.Command(securityPath, "add-generic-password", "-U", "-s", keychainService, "-a", keychainAccount, "-w", value)
	if outBytes, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("save write mode to Keychain: %v: %s", err, strings.TrimSpace(string(outBytes)))
	}
	return nil
}

func (keychainStore) del() error {
	cmd := exec.Command(securityPath, "delete-generic-password", "-s", keychainService, "-a", keychainAccount)
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 44 {
			return nil
		}
		return fmt.Errorf("delete write mode from Keychain: %w", err)
	}
	return nil
}

type fileStore struct{ path string }

func (fileStore) protected() bool { return false }

func (f fileStore) get() (string, error) {
	b, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func (f fileStore) set(value string) error {
	if err := os.MkdirAll(filepath.Dir(f.path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(f.path, []byte(value+"\n"), 0o600)
}

func (f fileStore) del() error {
	err := os.Remove(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// ModeHook, when set by Go test code, replaces the saved mode. It cannot be
// set from the environment or the command line.
var ModeHook func() State

// storeOverride replaces the platform store in tests.
var storeOverride modeStore

func platformStore() modeStore {
	if storeOverride != nil {
		return storeOverride
	}
	if runtime.GOOS == "darwin" {
		return keychainStore{}
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = os.TempDir()
	}
	return fileStore{path: filepath.Join(dir, "better-wa-cli", "write-mode")}
}

// now is replaced in tests.
var now = time.Now

// Load reads the saved write mode. A store that cannot be read counts as Off.
func Load() (State, error) {
	if ModeHook != nil {
		return ModeHook(), nil
	}
	st := platformStore()
	raw, err := st.get()
	if err != nil {
		return State{Mode: Off, Protected: st.protected()}, err
	}
	m, until := decodeState(raw, now())
	return State{Mode: m, Until: until, Protected: st.protected()}, nil
}

// save stores the mode. A zero duration means no expiry. Callers must have
// confirmed "on" with a human (see SetMode).
func save(m Mode, forDuration time.Duration) (State, error) {
	st := platformStore()
	if m == Off {
		if err := st.del(); err != nil {
			return State{}, err
		}
		return State{Mode: Off, Protected: st.protected()}, nil
	}
	var until time.Time
	if forDuration > 0 {
		until = now().Add(forDuration).Truncate(time.Second)
	}
	if err := st.set(encodeState(m, until)); err != nil {
		return State{}, err
	}
	return State{Mode: m, Until: until, Protected: st.protected()}, nil
}

// SetMode saves a write mode. Turning writes on, to "ask" or "on", is confirmed
// by the user in a dialog or terminal; turning them off never needs that.
func SetMode(ctx context.Context, m Mode, forDuration time.Duration) (State, error) {
	if m != Off {
		span := "без ограничения по времени"
		if forDuration > 0 {
			span = "на " + forDuration.String()
		}
		body := "Разрешить wacli отправлять, изменять и удалять сообщения от вашего аккаунта " + span + " БЕЗ вопросов?\n\nВ режиме «ask» каждое действие подтверждается отдельно."
		if m == Ask {
			body = "Разрешить агенту предлагать действия в WhatsApp от вашего аккаунта " + span + "?\n\nКаждое сообщение, правка или удаление будет показано вам в таком же окне и выполнится только после вашего «Отправить» / «Разрешить»."
		}
		answer, err := Confirm(ctx, Prompt{Title: "WhatsApp · режим записи", Body: body, Accept: "Разрешить"})
		if answer != Approved {
			msg := "the user did not confirm write mode \"" + string(m) + "\""
			if answer == NoChannel {
				msg = "write mode \"" + string(m) + "\" needs the user's confirmation in a dialog or terminal, and neither is available here"
			}
			if err != nil {
				msg += " (" + err.Error() + ")"
			}
			return State{}, &Error{Code: ExitDenied, Reason: "not_confirmed", Msg: msg}
		}
	}
	return save(m, forDuration)
}

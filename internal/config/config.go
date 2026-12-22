package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"go.yaml.in/yaml/v3"
)

const EnvStoreDir = "WACLI_STORE_DIR"

// EnvConfig selects the account config file independently of the store directory.
const EnvConfig = "WACLI_CONFIG"

const ConfigFileName = "config.yaml"

var accountNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

type AccountsConfig struct {
	DefaultAccount string                  `yaml:"default_account,omitempty"`
	Accounts       map[string]AccountEntry `yaml:"accounts,omitempty"`
}

type AccountEntry struct {
	Store string `yaml:"store"`
	Label string `yaml:"label,omitempty"`
}

type Account struct {
	Name            string `json:"name"`
	Label           string `json:"label,omitempty"`
	ConfiguredStore string `json:"configured_store"`
	StoreDir        string `json:"store_dir"`
	Default         bool   `json:"default"`
}

func DefaultStoreDir() string {
	if dir := os.Getenv(EnvStoreDir); dir != "" {
		return dir
	}
	return DefaultBaseDir()
}

// DefaultBaseDir returns wacli's platform default state root without honoring
// WACLI_STORE_DIR. Account config lives here so a temporary store override
// does not hide the account registry.
func DefaultBaseDir() string {
	xdgStateHome := os.Getenv("XDG_STATE_HOME")
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		if runtime.GOOS == "linux" && xdgStateHome != "" && filepath.IsAbs(xdgStateHome) {
			return filepath.Join(xdgStateHome, "wacli")
		}
		return ".wacli"
	}
	return defaultStoreDirFor(runtime.GOOS, home, xdgStateHome, pathExists)
}

func DefaultConfigPath() string {
	if path := os.Getenv(EnvConfig); path != "" {
		return path
	}
	return filepath.Join(DefaultBaseDir(), ConfigFileName)
}

func ValidateAccountName(name string) error {
	if name == "" {
		return fmt.Errorf("account name is required")
	}
	if strings.TrimSpace(name) != name {
		return fmt.Errorf("invalid account name %q: leading or trailing whitespace is not allowed", name)
	}
	if !accountNameRE.MatchString(name) {
		return fmt.Errorf("invalid account name %q: use letters, digits, '.', '_', or '-', starting with a letter or digit", name)
	}
	return nil
}

func LoadAccountsConfig(path string) (*AccountsConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg AccountsConfig
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		if errors.Is(err, io.EOF) {
			cfg = AccountsConfig{}
		} else {
			return nil, fmt.Errorf("parse account config %s: %w", path, err)
		}
	}
	if cfg.Accounts == nil {
		cfg.Accounts = map[string]AccountEntry{}
	}
	if err := validateAccountsConfig(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func validateAccountsConfig(cfg *AccountsConfig) error {
	for name, entry := range cfg.Accounts {
		if err := ValidateAccountName(name); err != nil {
			return err
		}
		if strings.TrimSpace(entry.Store) == "" {
			return fmt.Errorf("account %q store is required", name)
		}
		if strings.ContainsAny(entry.Store, "?#") {
			return fmt.Errorf("account %q store must not contain '?' or '#'", name)
		}
	}
	if cfg.DefaultAccount != "" {
		if err := ValidateAccountName(cfg.DefaultAccount); err != nil {
			return fmt.Errorf("default_account: %w", err)
		}
		if _, ok := cfg.Accounts[cfg.DefaultAccount]; !ok {
			return fmt.Errorf("default_account %q is not defined", cfg.DefaultAccount)
		}
	}
	return nil
}

func LoadAccountsConfigIfExists(path string) (*AccountsConfig, bool, error) {
	cfg, err := LoadAccountsConfig(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &AccountsConfig{Accounts: map[string]AccountEntry{}}, false, nil
		}
		return nil, false, err
	}
	return cfg, true, nil
}

func SaveAccountsConfig(path string, cfg *AccountsConfig) error {
	if cfg == nil {
		cfg = &AccountsConfig{}
	}
	if cfg.Accounts == nil {
		cfg.Accounts = map[string]AccountEntry{}
	}
	if err := validateAccountsConfig(cfg); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("encode account config: %w", err)
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create account config temp file: %w", err)
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("write account config: %w", err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("chmod account config temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("close account config temp file: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace account config: %w", err)
	}
	_ = os.Chmod(path, 0o600)
	return nil
}

func ResolveAccountStore(path, name string) (string, Account, error) {
	if err := ValidateAccountName(name); err != nil {
		return "", Account{}, err
	}
	cfg, err := LoadAccountsConfig(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", Account{}, fmt.Errorf("account config not found at %s; run `wacli accounts add %s`", path, name)
		}
		return "", Account{}, err
	}
	account, ok := cfg.Account(path, name)
	if !ok {
		return "", Account{}, fmt.Errorf("account %q is not configured; run `wacli accounts list`", name)
	}
	return account.StoreDir, account, nil
}

func (cfg *AccountsConfig) Account(path, name string) (Account, bool) {
	entry, ok := cfg.Accounts[name]
	if !ok {
		return Account{}, false
	}
	return Account{
		Name:            name,
		Label:           entry.Label,
		ConfiguredStore: entry.Store,
		StoreDir:        resolveConfiguredStore(filepath.Dir(path), entry.Store),
		Default:         cfg.DefaultAccount == name,
	}, true
}

func ListAccounts(path string, cfg *AccountsConfig) []Account {
	if cfg == nil {
		return nil
	}
	accounts := make([]Account, 0, len(cfg.Accounts))
	for name := range cfg.Accounts {
		account, _ := cfg.Account(path, name)
		accounts = append(accounts, account)
	}
	return accounts
}

func DefaultAccountStore(name string) string {
	return filepath.ToSlash(filepath.Join("accounts", name))
}

func resolveConfiguredStore(baseDir, store string) string {
	if filepath.IsAbs(store) {
		return filepath.Clean(store)
	}
	return filepath.Join(baseDir, store)
}

func defaultStoreDirFor(goos, home, xdgStateHome string, exists func(string) bool) string {
	legacy := filepath.Join(home, ".wacli")
	if goos != "linux" {
		return legacy
	}
	if xdgStateHome != "" && filepath.IsAbs(xdgStateHome) {
		return filepath.Join(xdgStateHome, "wacli")
	}
	xdgDefault := filepath.Join(home, ".local", "state", "wacli")
	if exists(legacy) && !exists(xdgDefault) {
		return legacy
	}
	return xdgDefault
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

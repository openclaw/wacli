package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openclaw/wacli/internal/config"
)

func TestAccountsAddNoAuthCreatesConfig(t *testing.T) {
	isolateAccountConfigHome(t)

	var stdout string
	stderr := captureRootStderr(t, func() {
		stdout = captureRootStdout(t, func() {
			if err := execute([]string{"accounts", "add", "personal", "--no-auth"}); err != nil {
				t.Fatalf("execute accounts add: %v", err)
			}
		})
	})
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
	if !strings.Contains(stdout, "Account personal added") {
		t.Fatalf("stdout = %q, want account added", stdout)
	}

	cfg, err := config.LoadAccountsConfig(config.DefaultConfigPath())
	if err != nil {
		t.Fatalf("LoadAccountsConfig: %v", err)
	}
	if cfg.DefaultAccount != "personal" {
		t.Fatalf("DefaultAccount = %q, want personal", cfg.DefaultAccount)
	}
	account, ok := cfg.Accounts["personal"]
	if !ok {
		t.Fatal("personal account missing")
	}
	if account.Store != "accounts/personal" {
		t.Fatalf("Store = %q, want accounts/personal", account.Store)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(config.DefaultConfigPath()), "accounts", "personal")); err != nil {
		t.Fatalf("account store not created: %v", err)
	}
}

func TestAccountsConfigOverride(t *testing.T) {
	isolateAccountConfigHome(t)
	defaultPath := config.DefaultConfigPath()
	path := filepath.Join(t.TempDir(), "settings", "accounts.yaml")
	t.Setenv(config.EnvConfig, path)

	for _, name := range []string{"personal", "work"} {
		captureRootStdout(t, func() {
			if err := execute([]string{"accounts", "add", name, "--no-auth"}); err != nil {
				t.Fatalf("accounts add %s: %v", name, err)
			}
		})
	}
	captureRootStdout(t, func() {
		if err := execute([]string{"accounts", "use", "work"}); err != nil {
			t.Fatalf("accounts use: %v", err)
		}
	})
	registry := listAccountsJSON(t)
	if registry.ConfigPath != path || registry.DefaultAccount != "work" || len(registry.Accounts) != 2 {
		t.Fatalf("unexpected account registry: %+v", registry)
	}
	storeDir, _, err := config.ResolveAccountStore(path, "work")
	if err != nil {
		t.Fatal(err)
	}
	wantStore := filepath.Join(filepath.Dir(path), "accounts", "work")
	if storeDir != wantStore {
		t.Fatalf("store = %q, want %q", storeDir, wantStore)
	}
	if _, err := os.Stat(wantStore); err != nil {
		t.Fatalf("account directory: %v", err)
	}
	if _, err := os.Stat(defaultPath); !os.IsNotExist(err) {
		t.Fatalf("default config was touched: %v", err)
	}
}

func TestAccountsAddValidatesBeforeSaving(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{
			name: "QR with JSON",
			args: []string{"--json", "accounts", "add", "personal", "--qr-format", "text"},
			want: "--qr-format=text cannot be combined with --json",
		},
		{name: "whitespace", args: []string{"accounts", "add", " personal ", "--no-auth"}, want: "whitespace"},
		{
			name: "negative",
			args: []string{"accounts", "add", "personal", "--history-days", "-1"},
			want: "--history-days cannot be negative",
		},
		{
			name: "above the pairing field",
			args: []string{"accounts", "add", "personal", "--history-max-per-chat", "4294967296"},
			want: "--history-max-per-chat cannot be above 4294967295",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateAccountConfigHome(t)

			err := execute(tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("execute error = %v, want %q", err, tc.want)
			}
			if _, statErr := os.Stat(config.DefaultConfigPath()); !os.IsNotExist(statErr) {
				t.Fatalf("config stat error = %v, want not exist", statErr)
			}
			storeDir := filepath.Join(filepath.Dir(config.DefaultConfigPath()), "accounts", "personal")
			if _, statErr := os.Stat(storeDir); !os.IsNotExist(statErr) {
				t.Fatalf("store stat error = %v, want not exist", statErr)
			}
		})
	}
}

type accountList struct {
	ConfigPath     string           `json:"config_path"`
	DefaultAccount string           `json:"default_account"`
	Accounts       []config.Account `json:"accounts"`
}

func listAccountsJSON(t *testing.T) accountList {
	t.Helper()
	stdout := captureRootStdout(t, func() {
		if err := execute([]string{"--json", "accounts", "list"}); err != nil {
			t.Fatal(err)
		}
	})
	var payload struct {
		Data accountList `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatal(err)
	}
	return payload.Data
}

func TestAccountsListJSON(t *testing.T) {
	isolateAccountConfigHome(t)
	if empty := listAccountsJSON(t); empty.Accounts == nil || len(empty.Accounts) != 0 {
		t.Fatalf("expected empty accounts array, got %+v", empty)
	}
	cfgPath := config.DefaultConfigPath()
	cfg := &config.AccountsConfig{
		DefaultAccount: "work",
		Accounts: map[string]config.AccountEntry{
			"personal": {Store: "accounts/personal"},
			"work":     {Store: "accounts/work"},
		},
	}
	if err := config.SaveAccountsConfig(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	registry := listAccountsJSON(t)
	if registry.DefaultAccount != "work" || len(registry.Accounts) != 2 {
		t.Fatalf("payload = %+v, want work and 2 accounts", registry)
	}
	if registry.Accounts[0].Name != "personal" || registry.Accounts[1].Name != "work" || !registry.Accounts[1].Default {
		t.Fatalf("accounts = %+v, want sorted personal/work with work default", registry.Accounts)
	}
}

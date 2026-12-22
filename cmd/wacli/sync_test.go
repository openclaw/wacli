package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncCommandExposesWebhookFlags(t *testing.T) {
	cmd := newSyncCmd(&rootFlags{})
	for _, name := range []string{"webhook", "webhook-secret", "webhook-secret-file", "webhook-allow-private", "webhook-events"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Fatalf("missing --%s flag", name)
		}
	}
}

func TestSyncCommandWebhookEventsDefaultsToMessage(t *testing.T) {
	cmd := newSyncCmd(&rootFlags{})
	flag := cmd.Flags().Lookup("webhook-events")
	if flag == nil {
		t.Fatal("missing --webhook-events flag")
	}
	if flag.DefValue != "message" {
		t.Fatalf("--webhook-events default = %q, want \"message\"", flag.DefValue)
	}
}

func TestSyncCommandRejectsUnknownWebhookEvent(t *testing.T) {
	cmd := newSyncCmd(&rootFlags{})
	cmd.SetArgs([]string{"--webhook", "https://example.test/hook", "--webhook-events", "message,presence"})

	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--webhook-events must be a comma-separated list of") {
		t.Fatalf("expected webhook-events validation error, got %v", err)
	}
}

func TestSyncCommandRequiresWebhookForEvents(t *testing.T) {
	cmd := newSyncCmd(&rootFlags{})
	cmd.SetArgs([]string{"--webhook-events", "receipt"})

	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--webhook-events requires --webhook") {
		t.Fatalf("expected webhook-events validation error, got %v", err)
	}
}

func TestSyncCommandRequiresWebhookForSecret(t *testing.T) {
	cmd := newSyncCmd(&rootFlags{})
	cmd.SetArgs([]string{"--webhook-secret", "secret"})

	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--webhook-secret requires --webhook") {
		t.Fatalf("expected webhook-secret validation error, got %v", err)
	}
}

func TestSyncCommandRejectsIneffectiveStaleThreshold(t *testing.T) {
	cmd := newSyncCmd(&rootFlags{})
	cmd.SetArgs([]string{"--stale-threshold", "2m20s"})

	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--stale-threshold must be less than 2m20s") {
		t.Fatalf("expected stale-threshold validation error, got %v", err)
	}
}

func TestSyncCommandRejectsInvalidPresenceMode(t *testing.T) {
	cmd := newSyncCmd(&rootFlags{})
	cmd.SetArgs([]string{"--presence-mode", "loud"})

	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--presence-mode must be one of: normal, quiet") {
		t.Fatalf("expected presence-mode validation error, got %v", err)
	}
}

func TestSyncWebhookSecretFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "synthetic")
	for _, tt := range []struct{ data, want string }{{" value ", " value "}, {"value\n", "value"}, {"value\r\n", "value"}, {"value\n\n", "value\n"}, {"", ""}, {" \n", ""}, {strings.Repeat("s", 65537), ""}} {
		if err := os.WriteFile(file, []byte(tt.data), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := readWebhookSecret(file)
		if (err != nil) != (tt.want == "") || got != tt.want {
			t.Errorf("wrong result for %d input bytes, error %v", len(tt.data), err)
		}
	}
	for _, path := range []string{t.TempDir(), filepath.Join(t.TempDir(), "missing")} {
		if _, err := readWebhookSecret(path); err == nil {
			t.Fatal("expected a regular file")
		}
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--webhook-secret-file", file}, "requires --webhook"},
		{[]string{"--webhook", "https://example.com", "--webhook-secret-file", file, "--webhook-secret="}, "mutually exclusive"},
	} {
		cmd := newSyncCmd(&rootFlags{})
		cmd.SetArgs(tc.args)
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("got %v, want %s", err, tc.want)
		}
	}
}

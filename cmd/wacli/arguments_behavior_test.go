package main

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/config"
	"github.com/openclaw/wacli/internal/store"
)

func TestUnsafeArgumentsLeaveArchiveUntouched(t *testing.T) {
	seed := t.TempDir()
	db := openPruneStore(t, seed)
	old := time.Unix(1_000_000_000, 0)
	for _, jid := range []string{"10001@s.whatsapp.net", "10002@s.whatsapp.net"} {
		if err := db.UpsertChat(jid, "dm", jid, old); err != nil {
			t.Fatal(err)
		}
		if err := db.UpsertMessage(store.UpsertMessageParams{ChatJID: jid, SenderJID: jid, MsgID: "m", Timestamp: old, Text: "synthetic"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
		help string
	}{
		{"chat cleanup", []string{"chats", "cleanup", "--jid", "", "--confirm"}, ""},
		{"account cleanup", []string{"--account", "", "store", "cleanup", "--confirm"}, ""},
		{"store cleanup", []string{"--store", "", "store", "cleanup", "--confirm"}, ""},
		{"short help", []string{"messages", "export", "--chat", "", "--output", "-h"}, "messages export"},
		{"long help", []string{"messages", "export", "--chat", "", "--output", "--help"}, "messages export"},
		{"help command", []string{"help", "messages", "export"}, "messages export"},
		{"store help", []string{"--store", "--help", "messages", "list"}, "messages list"},
		{"export", []string{"messages", "export", "--chat", "  ", "--output", ""}, ""},
		{"output", []string{"messages", "export", "--output", ""}, ""},
		{"sender", []string{"messages", "list", "--sender", ""}, ""},
		{"before", []string{"messages", "list", "--before="}, ""},
		{"after", []string{"messages", "list", "--after", ""}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateAccountConfigHome(t)
			t.Setenv("WACLI_READONLY", "")
			t.Chdir(t.TempDir())
			dir := config.DefaultStoreDir()
			if err := os.CopyFS(dir, os.DirFS(seed)); err != nil {
				t.Fatal(err)
			}
			files := []string{filepath.Join(dir, "session.db")}
			if tc.help == "messages export" {
				files = append(files, "-h", "--help")
			}
			for _, file := range files {
				if err := os.WriteFile(file, []byte("sentinel"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			before := argumentFiles(t, dir, ".")
			var err error
			var stdout string
			stderr := captureRootStderr(t, func() {
				stdout = captureRootStdout(t, func() { err = execute(tc.args) })
			})
			if !maps.Equal(before, argumentFiles(t, dir, ".")) {
				t.Error("archive, session, or working directory changed")
			}
			if tc.help != "" {
				if err != nil || stderr != "" || !strings.Contains(stdout, "wacli "+tc.help) || strings.Contains(stdout, "synthetic") {
					t.Errorf("wanted help only, got %q, %q, %v", stdout, stderr, err)
				}
			} else if commandExitCode(err) != 1 || stdout != "" || stderr == "" {
				t.Errorf("wanted usage error without stdout, got %q, %q, %v", stdout, stderr, err)
			}
		})
	}
}

func argumentFiles(t *testing.T, dirs ...string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				files[path] = "directory"
				return nil
			}
			data, err := os.ReadFile(path)
			files[path] = string(data)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return files
}

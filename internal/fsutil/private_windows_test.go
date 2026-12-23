package fsutil_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"github.com/openclaw/wacli/internal/fsutil"
	"github.com/openclaw/wacli/internal/sqliteutil"
	"golang.org/x/sys/windows"
)

func checkAccountAccess(t *testing.T, path string) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("%s: %v", filepath.Base(path), err)
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount != 1 {
		t.Fatalf("%s: expected one account entry", filepath.Base(path))
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(acl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(user.User.Sid) {
		t.Fatalf("%s: expected current account access", filepath.Base(path))
	}
}

func TestWindowsStoreFiles(t *testing.T) {
	root := t.TempDir()
	db := filepath.Join(root, "sample.db")
	files := []string{db, db + "-wal", db + "-shm", db + "-journal"}
	for _, path := range files {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := sqliteutil.RestrictFiles(db); err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		checkAccountAccess(t, path)
	}
	for _, write := range []func(string, []byte) error{fsutil.WritePrivateFile, fsutil.WritePrivateFileAtomic} {
		path := filepath.Join(root, "state")
		if err := write(path, []byte("sample")); err != nil {
			t.Fatal(err)
		}
		checkAccountAccess(t, path)
	}
}

func TestWindowsStoreLongPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("a", 120), strings.Repeat("b", 120))
	if err := fsutil.EnsurePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := fsutil.WritePrivateFileAtomic(filepath.Join(dir, "state"), nil); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsStoreJunction(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", "alias", "target")
	link.Dir = root
	if err := link.Run(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "alias")
	t.Setenv("USERPROFILE", target)
	if err := fsutil.EnsurePrivateDir(dir); err == nil {
		t.Fatal("expected a dedicated directory")
	}
	t.Setenv("USERPROFILE", root)
	if err := fsutil.EnsurePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	checkAccountAccess(t, target)
}

func TestWindowsStoreCLI(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the CLI")
	}
	home := t.TempDir()
	exe := filepath.Join(home, "wacli.exe")
	build := exec.Command("go", "build", "-tags", "sqlite_fts5", "-o", exe, "./cmd/wacli")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("WACLI_CONFIG", filepath.Join(home, "config.yaml"))
	t.Setenv("WACLI_READONLY", "")
	for _, kind := range []string{"new", "existing"} {
		dir := filepath.Join(home, kind)
		if kind == "existing" {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"LOCK", "session.db", "wacli.db"} {
				if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		cmd := exec.Command(exe, "--store", dir, "--json", "doctor")
		if err := cmd.Run(); err != nil {
			t.Fatalf("doctor: %v", err)
		}
		checkAccountAccess(t, dir)
		next := filepath.Join(dir, "next")
		if err := os.WriteFile(next, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		checkAccountAccess(t, next)
		for _, name := range []string{"LOCK", "session.db", "wacli.db"} {
			checkAccountAccess(t, filepath.Join(dir, name))
		}
	}
}

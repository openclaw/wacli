package delegate

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func pipePath(storeDir string) (string, error) {
	path, err := filepath.Abs(storeDir)
	if err != nil {
		return "", err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`\\.\pipe\wacli-send-%x`, sha256.Sum256([]byte(strings.ToLower(path)))), nil
}

func Dial(ctx context.Context, storeDir string) (net.Conn, error) {
	path, err := pipePath(storeDir)
	if err != nil {
		return nil, err
	}
	conn, err := winio.DialPipeContext(ctx, path)
	if err != nil {
		return nil, err
	}
	if err := checkPipeServer(conn); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("verify delegate pipe server: %w", err)
	}
	return conn, nil
}

// The listener ACL checks the client. Verify the server independently on
// the connected handle before writing any command data.
func checkPipeServer(conn net.Conn) error {
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return fmt.Errorf("missing pipe handle")
	}
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(windows.Handle(f.Fd()), &pid); err != nil {
		return err
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	owner, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	if !owner.User.Sid.Equals(me.User.Sid) {
		return fmt.Errorf("delegate process belongs to another user")
	}
	return nil
}

func Listen(storeDir string) (net.Listener, error) {
	path, err := pipePath(storeDir)
	if err != nil {
		return nil, err
	}
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("get delegate pipe owner: %w", err)
	}
	// Do not touch legacy AF_UNIX files: Windows may refuse even Lstat on them.
	// The protected DACL grants access only to this process's Windows user.
	return winio.ListenPipe(path, &winio.PipeConfig{
		SecurityDescriptor: "D:P(A;;GA;;;" + user.User.Sid.String() + ")",
	})
}

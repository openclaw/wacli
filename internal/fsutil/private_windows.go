package fsutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func nativePath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil || len(abs) < 248 || strings.HasPrefix(abs, `\\?\`) || strings.HasPrefix(abs, `\\.\`) {
		return abs, err
	}
	if strings.HasPrefix(abs, `\\`) {
		return `\\?\UNC\` + abs[2:], nil
	}
	return `\\?\` + abs, nil
}

func EnsurePrivateDir(path string) error {
	abs, err := nativePath(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return fmt.Errorf("create parent: %w", err)
	}
	return restrictPath(abs, true)
}

func RestrictFile(path string) error {
	abs, err := nativePath(path)
	if err != nil {
		return err
	}
	return restrictPath(abs, false)
}

func restrictOpenFile(f *os.File) error {
	return RestrictFile(f.Name())
}

func checkStoreDirectory(h windows.Handle) error {
	var buf [32768]uint16
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil {
		return err
	}
	if n == 0 || n >= uint32(len(buf)) {
		return errors.New("cannot resolve store directory")
	}
	target := windows.UTF16ToString(buf[:n])
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	var volume [32768]uint16
	if err := windows.GetVolumePathName(&buf[0], &volume[0], uint32(len(volume))); err != nil {
		return err
	}
	root, err := os.Stat(windows.UTF16ToString(volume[:]))
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	profile, _ := os.Stat(home)
	if os.SameFile(info, root) || (profile != nil && os.SameFile(info, profile)) {
		return errors.New("choose a dedicated store directory")
	}
	return nil
}

func restrictPath(path string, directory bool) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	flags := ""
	if directory {
		flags = "OICI"
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;" + flags + ";FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return err
	}
	if directory && filepath.Dir(path) != path {
		attrs := windows.SecurityAttributes{SecurityDescriptor: sd}
		attrs.Length = uint32(unsafe.Sizeof(attrs))
		if err := windows.CreateDirectory(name, &attrs); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return fmt.Errorf("create private directory: %w", err)
		}
	}
	attrs := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if directory {
		attrs = windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.WRITE_DAC|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		attrs, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	if directory {
		if err := checkStoreDirectory(h); err != nil {
			return err
		}
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (!directory && info.NumberOfLinks != 1) {
		return errors.New("expected a dedicated store path")
	}
	current, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := current.Owner()
	if err != nil {
		return err
	}
	if owner == nil || (!owner.Equals(user.User.Sid) && !owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) && !owner.IsWellKnown(windows.WinLocalSystemSid)) {
		return errors.New("expected a store owned by the current account or the system")
	}
	// Update this object only. Existing children are handled by name.
	if err := windows.SetKernelObjectSecurity(h, windows.DACL_SECURITY_INFORMATION, sd); err != nil {
		return fmt.Errorf("set private access: %w", err)
	}
	applied, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	control, _, err := applied.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		return errors.New("store requires a filesystem with private access lists")
	}
	return nil
}

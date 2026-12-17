//go:build windows

package links

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

type mountInspect struct {
	Exists       bool
	IsLink       bool
	MountKind    string
	RawTarget    string
	RealTarget   string
	TargetBroken bool
}

func defaultMountKind() string {
	return MountKindJunction
}

func normalizeWindowsTarget(raw string) string {
	p := strings.TrimSpace(raw)
	for _, prefix := range []string{`\??\`, `\\?\`, `\\.\`} {
		if after, ok := strings.CutPrefix(p, prefix); ok {
			p = after
			break
		}
	}
	return filepath.Clean(p)
}

func inspectMount(linkPath string) (mountInspect, error) {
	info, err := os.Lstat(linkPath)
	if errors.Is(err, os.ErrNotExist) {
		return mountInspect{}, nil
	}
	if err != nil {
		return mountInspect{}, err
	}
	res := mountInspect{Exists: true}
	pUTF16, err := windows.UTF16PtrFromString(linkPath)
	if err != nil {
		return res, err
	}
	attrs, err := windows.GetFileAttributes(pUTF16)
	if err != nil {
		return res, err
	}
	isReparse := attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	isSymlink := info.Mode()&os.ModeSymlink != 0
	if !isReparse && !isSymlink {
		return res, nil
	}
	res.IsLink = true
	if isSymlink {
		res.MountKind = MountKindSymlink
	} else {
		res.MountKind = MountKindJunction
	}
	raw, err := os.Readlink(linkPath)
	if err != nil {
		return res, err
	}
	res.RawTarget = normalizeWindowsTarget(raw)
	resolved := res.RawTarget
	if !filepath.IsAbs(resolved) {
		resolved = filepath.Join(filepath.Dir(linkPath), resolved)
	}
	if realTarget, evalErr := filepath.EvalSymlinks(resolved); evalErr != nil {
		res.TargetBroken = true
	} else {
		res.RealTarget = normalizeWindowsTarget(realTarget)
	}
	return res, nil
}

// createMount creates an NTFS directory junction so Windows users do not need
// Administrator privileges or Developer Mode to map local runtime repositories.
func createMount(linkPath, targetRealPath string) (string, error) {
	target := normalizeWindowsTarget(targetRealPath)
	if isWindowsUNCPath(target) {
		return "", fmt.Errorf("UNC path %q is not supported for Windows directory junctions", target)
	}
	if err := createJunction(linkPath, target); err != nil {
		return "", fmt.Errorf("create junction %s -> %s: %w", linkPath, target, err)
	}
	return MountKindJunction, nil
}

func createJunction(linkPath, target string) error {
	if err := os.Mkdir(linkPath, 0o755); err != nil {
		return err
	}
	succeeded := false
	defer func() {
		if !succeeded {
			_ = os.Remove(linkPath)
		}
	}()

	linkUTF16, err := windows.UTF16PtrFromString(linkPath)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(
		linkUTF16,
		windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)

	buf := buildMountPointReparseBuffer(`\??\`+target, target)
	var returned uint32
	if err := windows.DeviceIoControl(
		handle,
		windows.FSCTL_SET_REPARSE_POINT,
		&buf[0],
		uint32(len(buf)),
		nil,
		0,
		&returned,
		nil,
	); err != nil {
		return err
	}
	succeeded = true
	return nil
}

func buildMountPointReparseBuffer(substituteName, printName string) []byte {
	subUTF16 := utf16.Encode([]rune(substituteName))
	prtUTF16 := utf16.Encode([]rune(printName))
	subBytes := len(subUTF16) * 2
	prtBytes := len(prtUTF16) * 2
	// Header (8 bytes) + MountPoint header (8 bytes) + sub + NUL(2) + prt + NUL(2).
	dataLen := 8 + subBytes + 2 + prtBytes + 2
	buf := make([]byte, 8+dataLen)

	binary.LittleEndian.PutUint32(buf[0:4], windows.IO_REPARSE_TAG_MOUNT_POINT)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(dataLen))
	binary.LittleEndian.PutUint16(buf[6:8], 0)
	binary.LittleEndian.PutUint16(buf[8:10], 0)
	binary.LittleEndian.PutUint16(buf[10:12], uint16(subBytes))
	binary.LittleEndian.PutUint16(buf[12:14], uint16(subBytes+2))
	binary.LittleEndian.PutUint16(buf[14:16], uint16(prtBytes))

	offset := 16
	for _, u := range subUTF16 {
		binary.LittleEndian.PutUint16(buf[offset:offset+2], u)
		offset += 2
	}
	offset += 2 // NUL terminator for substituteName
	for _, u := range prtUTF16 {
		binary.LittleEndian.PutUint16(buf[offset:offset+2], u)
		offset += 2
	}
	_ = unsafe.Sizeof(uint16(0))
	return buf
}

func removeMount(linkPath string) error {
	insp, err := inspectMount(linkPath)
	if err != nil {
		return err
	}
	if !insp.Exists {
		return nil
	}
	if !insp.IsLink {
		return fmt.Errorf("refusing to remove %s: not a junction or symlink", linkPath)
	}
	// Non-recursive os.Remove deletes only the reparse point, never target files.
	return os.Remove(linkPath)
}

func sameCanonicalPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return strings.EqualFold(normalizeWindowsTarget(a), normalizeWindowsTarget(b))
}

package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// busyErr: access denied, sharing violation, lock violation, or a file that is on its way out.
func busyErr(err error) bool {
	var n windows.Errno
	return errors.As(err, &n) && (n == windows.ERROR_ACCESS_DENIED || n == windows.ERROR_SHARING_VIOLATION || n == windows.ERROR_LOCK_VIOLATION || n == windows.ERROR_DELETE_PENDING)
}

func dcsRunning() string {
	h, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	for err = windows.Process32First(h, &p); err == nil; err = windows.Process32Next(h, &p) {
		switch n := windows.UTF16ToString(p.ExeFile[:]); strings.ToLower(n) {
		case "dcs.exe", "dcs_updater.exe", "dcs_server.exe":
			return n
		}
	}
	return ""
}

func freeSpace(dir string) (uint64, bool) {
	for !isDir(dir) {
		up := filepath.Dir(dir)
		if up == dir {
			return 0, false
		}
		dir = up
	}
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, false
	}
	var free uint64
	if windows.GetDiskFreeSpaceEx(p, &free, nil, nil) != nil {
		return 0, false
	}
	return free, true
}

func regString(root registry.Key, path, name string) string {
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	s, _, _ := k.GetStringValue(name)
	return s
}

func savedGamesRoot() string {
	if p, err := windows.KnownFolderPath(windows.FOLDERID_SavedGames, 0); err == nil {
		return p
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Saved Games")
}

func downloadsDir() string {
	if p, err := windows.KnownFolderPath(windows.FOLDERID_Downloads, 0); err == nil {
		return p
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Downloads")
}

func mainCandidates() (out []string) {
	for _, k := range []string{"DCS World", "DCS World OpenBeta"} {
		out = append(out, regString(registry.CURRENT_USER, `Software\Eagle Dynamics\`+k, "Path"))
	}
	if steam := regString(registry.CURRENT_USER, `Software\Valve\Steam`, "SteamPath"); steam != "" {
		libs := append([]string{steam}, steamLibraries(filepath.Join(steam, "steamapps", "libraryfolders.vdf"))...)
		for _, l := range libs {
			out = append(out, filepath.Join(filepath.FromSlash(l), "steamapps", "common", "DCSWorld"))
		}
	}
	for d := 'C'; d <= 'Z'; d++ {
		root := string(d) + `:\`
		for _, s := range []string{`Program Files\Eagle Dynamics\DCS World`, `Program Files\Eagle Dynamics\DCS World OpenBeta`, `Eagle Dynamics\DCS World`, `DCS World`, `DCS World OpenBeta`, `Games\DCS World`, `Juegos\DCS World`} {
			out = append(out, root+s)
		}
	}
	return
}

func ovgmeRoot() string {
	if p := os.Getenv("ProgramData"); p != "" {
		return filepath.Join(p, "OvGME")
	}
	return `C:\ProgramData\OvGME`
}

type shFileOp struct {
	hwnd  uintptr
	fn    uint32
	from  *uint16
	to    *uint16
	flags uint16
	abort int32
	mapp  uintptr
	title *uint16
}

// recycle sends a folder to the Recycle Bin; it never deletes for good.
// markWeb says that a file comes from the internet, as browsers do, so that Windows checks it before opening it.
func markWeb(p string) {
	if _, err := os.Stat(p + ":Zone.Identifier"); err != nil {
		os.WriteFile(p+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0o644)
	}
}

func recycle(p string) error {
	from, err := windows.UTF16FromString(p)
	if err != nil {
		return err
	}
	from = append(from, 0) // the list ends with two zeros
	// delete, with undo, no questions asked except when Windows would delete for good
	op := shFileOp{fn: 3, from: &from[0], flags: 0x40 | 0x10 | 0x4 | 0x400 | 0x4000}
	r, _, _ := windows.NewLazySystemDLL("shell32.dll").NewProc("SHFileOperationW").Call(uintptr(unsafe.Pointer(&op)))
	if r != 0 || op.abort != 0 || exists(p) {
		return fail("cant-recycle", p)
	}
	return nil
}

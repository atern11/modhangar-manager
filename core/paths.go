package core

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf16"
)

var errCrash = errors.New("crash") // only in tests: the program disappears here

func randomTag() string { b := make([]byte, 4); rand.Read(b); return hex.EncodeToString(b) }

// roomOf is freeSpace, except in the tests.
var roomOf = freeSpace

// needRoom checks that so many bytes fit in the drive of a folder, with some to spare. The error says how many are
// needed and how many there are.
func needRoom(dir string, bytes int64) error {
	need := uint64(max(bytes, 0)) + 200<<20
	if free, ok := roomOf(dir); ok && free < need {
		return fail("no-room", fmt.Sprintf("%s|%d|%d", drive(dir), need, free))
	}
	return nil
}

// drive is what the player calls the place: «E:», not a folder inside of ours.
func drive(p string) string {
	if v := filepath.VolumeName(p); v != "" {
		return v
	}
	return p
}

func wrapIO(err error) error {
	var known *Err
	if err == nil || errors.As(err, &known) {
		return err
	}
	var pe *fs.PathError
	var le *os.LinkError
	where := ""
	if errors.As(err, &pe) {
		where = pe.Path
	} else if errors.As(err, &le) {
		where = le.New
	}
	var no syscall.Errno
	if errors.Is(err, syscall.ENOSPC) || errors.As(err, &no) && (no == 39 || no == 112) && os.PathSeparator == '\\' {
		return fail("disk-full", drive(where))
	}
	if errors.As(err, &no) && (no == 32 || no == 33) && os.PathSeparator == '\\' {
		return fail("file-in-use", where) // Windows: another program has it open
	}
	if where != "" && notExist(err) {
		return fail("no-mod", where)
	}
	if errors.Is(err, os.ErrPermission) {
		return fail("cant-write", where)
	}
	return err
}

func canWrite(dir string) error {
	p := filepath.Join(dir, ".modhangar-"+randomTag())
	f, err := os.Create(p)
	if err != nil {
		return err
	}
	f.Close()
	return os.Remove(p)
}

func isMainDir(p string) bool {
	for _, s := range []string{"bin/DCS.exe", "bin-mt/DCS.exe", "bin/DCS_updater.exe"} {
		if exists(osPath(p, s)) {
			return true
		}
	}
	return false
}

// Found is what the manager works out on its own at the first start.
type Found struct {
	Saved     []string      `json:"saved"`
	Main      []string      `json:"main"`
	Downloads string        `json:"downloads"`
	Library   string        `json:"library"`
	OvGME     []OvGMEConfig `json:"ovgme"`
}

// Detect looks for DCS, its Saved Games folders and an OvGME already set up.
func Detect() Found {
	f := Found{Saved: []string{}, Main: []string{}, Downloads: downloadsDir(), OvGME: ReadOvGME(ovgmeRoot())}
	root := savedGamesRoot()
	for _, n := range []string{"DCS", "DCS.openbeta", "DCS.release", "DCS.dedicated_server"} {
		if p := filepath.Join(root, n); isDir(p) {
			f.Saved = append(f.Saved, p)
		}
	}
	seen := map[string]bool{}
	for _, p := range mainCandidates() {
		if p == "" {
			continue
		}
		p = filepath.Clean(p)
		if k := strings.ToLower(p); !seen[k] && isMainDir(p) {
			seen[k] = true
			f.Main = append(f.Main, p)
		}
	}
	home, _ := os.UserHomeDir()
	f.Library = filepath.Join(home, "Modhangar Mods")
	// Mods are big: with DCS on another drive, that drive is the one with room, and copies stay quick.
	if len(f.Main) > 0 {
		if v := filepath.VolumeName(f.Main[0]); v != "" && !sameVolume(home, f.Main[0]) {
			f.Library = v + string(filepath.Separator) + "Modhangar Mods"
		}
	}
	return f
}

var versionRe = regexp.MustCompile(`"version"\s*:\s*"([\d.]+)"`)

// dcsVersion reads the installed version from the updater's own file.
func (e *Engine) dcsVersion() string { return dcsVersionIn(e.cfg.MainDir) }

func dcsVersionIn(main string) string {
	if main == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(main, "autoupdate.cfg"))
	if err != nil {
		return ""
	}
	if m := versionRe.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

var vdfPath = regexp.MustCompile(`"path"\s+"([^"]+)"`)

func steamLibraries(vdf string) (out []string) {
	b, err := os.ReadFile(vdf)
	if err != nil {
		return nil
	}
	for _, m := range vdfPath.FindAllSubmatch(b, -1) {
		out = append(out, strings.ReplaceAll(string(m[1]), `\\`, `\`))
	}
	return
}

// OvGMEConfig is one of the configurations of OvGME, read from its own files and never written.
type OvGMEConfig struct {
	Title string   `json:"title"`
	Root  string   `json:"root"`
	Mods  string   `json:"mods"`
	On    []string `json:"on"` // mods switched on there now
}

// The file is the program's C structure as it is in memory: a flag, a title of 64 letters, and paths of 260.
type ovgmeRaw struct {
	Active, _       uint8
	Title           [64]uint16
	Root            [260]uint16
	Cust, _         uint8
	Conf, Mods, Bak [260]uint16
	Other           [260]uint16
}

func wstr(u []uint16) string {
	for i, c := range u {
		if c == 0 {
			u = u[:i]
			break
		}
	}
	return string(utf16.Decode(u))
}

// ReadOvGME finds OvGME's configurations in its data folder.
func ReadOvGME(root string) []OvGMEConfig {
	out := []OvGMEConfig{}
	size := int64(binary.Size(ovgmeRaw{}))
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		st, err := d.Info()
		if err != nil || st.Size() != size {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		var r ovgmeRaw
		if binary.Read(bytes.NewReader(b), binary.LittleEndian, &r) != nil {
			return nil
		}
		c := OvGMEConfig{Title: wstr(r.Title[:]), Root: wstr(r.Root[:]), Mods: wstr(r.Mods[:]), On: []string{}}
		if c.Title == "" || !isDir(c.Root) || !isDir(c.Mods) {
			return nil
		}
		if on, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "*.bck")); on != nil {
			for _, o := range on {
				c.On = append(c.On, strings.TrimSuffix(filepath.Base(o), ".bck"))
			}
		}
		out = append(out, c)
		return nil
	})
	return out
}

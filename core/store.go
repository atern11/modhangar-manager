// Package core is the engine of the mod manager: it knows nothing about the window.
package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Target is one of the two places where DCS mods go.
type Target string

const (
	Saved Target = "saved" // Saved Games\DCS
	Main  Target = "main"  // the game folder
)

var Targets = []Target{Saved, Main}

func (t Target) Valid() bool { return t == Saved || t == Main }

// Config is what the player chooses.
type Config struct {
	SavedDir   string `json:"savedDir"`
	MainDir    string `json:"mainDir"`
	LibSaved   string `json:"libSaved"`
	LibMain    string `json:"libMain"`
	BackupDir  string `json:"backupDir"`
	Downloads  string `json:"downloads"`
	Lang       string `json:"lang"`
	Ready      bool   `json:"ready"`
	AutoUpdate bool   `json:"autoUpdate"` // new versions of this program go in when it opens
	NoLinks    bool   `json:"noLinks"`    // the website's «Open in the app» button doesn't open this program
	NoTray     bool   `json:"noTray"`     // minimising leaves the window in the taskbar instead of beside the clock
	CloseTray  bool   `json:"closeTray"`  // closing puts it beside the clock too
	NoNotices  bool   `json:"noNotices"`  // Windows doesn't tell of new versions
	AtLogin    bool   `json:"atLogin"`    // it opens with Windows, beside the clock
}

func (c Config) Dest(t Target) string {
	if t == Main {
		return c.MainDir
	}
	return c.SavedDir
}

func (c Config) Lib(t Target) string {
	if t == Main {
		return c.LibMain
	}
	return c.LibSaved
}

// FileRec is a file a mod has put in DCS, as it was left there.
type FileRec struct {
	Path  string `json:"p"` // relative, with forward slashes
	Size  int64  `json:"s"`
	MTime int64  `json:"m"`
}

// Status of a layer. Anything other than active was cut short and is finished or undone at the next start.
const (
	stActive     = "active"
	stInstalling = "installing"
	stRemoving   = "removing"
)

// Layer is a mod that is switched on in one target. Later layers win over earlier ones.
type Layer struct {
	Mod    string    `json:"mod"`
	Target Target    `json:"target"`
	Status string    `json:"status"`
	At     time.Time `json:"at"`
	DCS    string    `json:"dcs"`
	Files  []FileRec `json:"files"`
	Dirs   []string  `json:"dirs"` // folders that did not exist before

	idx map[string]int
}

func (l *Layer) find(key string) (FileRec, bool) {
	if l.idx == nil {
		l.idx = make(map[string]int, len(l.Files))
		for i, f := range l.Files {
			l.idx[keyOf(f.Path)] = i
		}
	}
	i, ok := l.idx[key]
	if !ok {
		return FileRec{}, false
	}
	return l.Files[i], true
}

// Meta is what we know about a mod of the library beyond its files.
type Meta struct {
	Catalog   string    `json:"catalog,omitempty"` // id on Modhangar; "-" when the player said it is none
	Version   string    `json:"version,omitempty"`
	Installed time.Time `json:"installed,omitempty"`
	File      string    `json:"file,omitempty"`
}

// Profile is a named set of mods, in the order they are switched on.
type Profile struct {
	Name string   `json:"name"`
	Mods []string `json:"mods"`
	// The skins that were off inside each pack, by pack and target. nil in the profiles made before skins existed.
	Off map[string][]string `json:"off,omitempty"`
	// The skins put by hand, or kept from them: the ones that were on and the ones that were off. Any other stays as it is.
	Mine    []string `json:"mine,omitempty"`
	MineOff []string `json:"mineOff,omitempty"`
	V       int      `json:"v,omitempty"` // 2: it knows about skins
}

type state struct {
	Layers    []*Layer                      `json:"layers"`
	Originals map[Target]map[string]FileRec `json:"originals"`
	Meta      map[string]*Meta              `json:"meta"`
	Profiles  []Profile                     `json:"profiles"`
	Paused    []string                      `json:"paused"`
	Online    []string                      `json:"online,omitempty"` // mods that the online mode has switched off
	Groups    []Group                       `json:"groups,omitempty"`
	SkinsOff  map[string][]string           `json:"skinsOff,omitempty"` // skins the player has off inside a pack, by pack and target
	Hunt      *Hunt                         `json:"hunt,omitempty"`
	Setups    []*Setup                      `json:"setups,omitempty"`
	DCSSeen   string                        `json:"dcsSeen"`
}

func newState() *state {
	return &state{Originals: map[Target]map[string]FileRec{Saved: {}, Main: {}}, Meta: map[string]*Meta{}}
}

// writeJSON never leaves half a file: it writes beside and swaps.
func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return rename(tmp, path)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func notExist(err error) bool { return errors.Is(err, os.ErrNotExist) }

// keyOf makes two spellings of the same Windows path equal.
func keyOf(rel string) string { return strings.ToLower(rel) }

func nameKey(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

// Err is an error with a code the window translates.
type Err struct {
	Code string
	Arg  string
}

func (e *Err) Error() string {
	if e.Arg == "" {
		return e.Code
	}
	return e.Code + "|" + e.Arg
}

func fail(code string, arg ...string) error { return &Err{code, strings.Join(arg, " ")} }

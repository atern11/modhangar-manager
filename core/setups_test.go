package core

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func zipOf(t *testing.T, p string, files ...string) string {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, n := range files {
		w, _ := z.Create(n)
		w.Write([]byte("x"))
	}
	z.Close()
	f.Close()
	return p
}

func (w *world) view(name string) SetupView {
	w.t.Helper()
	for _, s := range w.Setups() {
		if s.Name == name {
			return s
		}
	}
	w.t.Fatal("no setup ", name)
	return SetupView{}
}

func TestSetupLife(t *testing.T) {
	w := newWorld(t)
	put(t, w.c.MainDir, "Mods/aircraft/F-16C/a.lua", "original", old)
	put(t, w.c.MainDir, "Mods/aircraft/F-16C/b.lua", "original", old)
	put(t, w.c.SavedDir, "Config/options.lua", "o", old)
	z := zipOf(t, filepath.Join(w.dir, "dl", "P.zip"), "F16V-PoBit.exe", "tools/unins000.exe", "leeme.txt")
	n, err := w.KeepSetup(z, nil, "f-16v-pobit", "F-16V PoBIT", "3.5.3")
	w.ok(err)
	v := w.view(n)
	if len(v.Programs) != 2 || v.Programs[0] != "F16V-PoBit.exe" || v.Files != 0 || v.Open {
		t.Fatalf("%+v", v)
	}
	if _, _, err := w.SetupBegin(n, "../fuera.exe", true, nil); err == nil {
		t.Fatal("opened something else")
	}
	p, dir, err := w.SetupBegin(n, "F16V-PoBit.exe", true, nil)
	w.ok(err)
	if !exists(p) || filepath.Dir(p) != dir {
		t.Fatal(p, dir)
	}
	// Meanwhile nothing else moves, also after closing the program.
	put(t, w.c.LibSaved, "Otro/Mods/tech/Otro/entry.lua", "x", old)
	if err := w.Enable("Otro"); err == nil || !strings.HasPrefix(err.Error(), "setup-open|") {
		t.Fatal(err)
	}
	e, err := Open(filepath.Join(w.dir, "app"))
	w.ok(err)
	e.Running = w.Running
	w.Engine = e
	// The author's program does its thing. So does DCS with its own files.
	now := time.Now()
	put(t, w.c.MainDir, "Mods/aircraft/F-16C/a.lua", "changed", now)
	put(t, w.c.MainDir, "Mods/aircraft/F-16C/nuevo.dll", "n", now)
	put(t, w.c.SavedDir, "Mods/tech/PoBit/entry.lua", "e", now)
	put(t, w.c.SavedDir, "Config/options.lua", "oo", now)
	put(t, w.c.SavedDir, "Logs/dcs.log", "l", now)
	d, err := w.SetupEnd(n, true)
	w.ok(err)
	if d != (SetupDone{Added: 2, Changed: 1, Files: 3, Name: n}) {
		t.Fatalf("%+v", d)
	}
	v = w.view(n)
	if v.Open || v.Files != 3 || v.Main != 2 || v.Damage != (Damage{}) || v.Exe != "F16V-PoBit.exe" {
		t.Fatalf("%+v", v)
	}
	if exists(w.photoPath()) {
		t.Fatal("the note stays")
	}
	if l := w.LooseMods(); len(l) != 0 {
		t.Fatalf("%+v", l)
	}
	// Another mod over it is warned about.
	put(t, w.c.LibMain, "Cabina/Mods/aircraft/F-16C/a.lua", "mine", old)
	pl, err := w.PlanFor("Cabina")
	w.ok(err)
	if len(pl.Setups) != 1 || pl.Setups[0] != (Clash{Mod: n, Files: 1}) {
		t.Fatalf("%+v", pl)
	}
	// A patch puts one back and deletes another.
	put(t, w.c.MainDir, "Mods/aircraft/F-16C/a.lua", "original2", now.Add(time.Hour))
	os.Remove(osPath(w.c.MainDir, "Mods/aircraft/F-16C/nuevo.dll"))
	if v = w.view(n); v.Damage != (Damage{Missing: 1, Changed: 1}) {
		t.Fatalf("%+v", v)
	}
	// It is uninstalled with its own program.
	_, _, err = w.SetupBegin(n, "F16V-PoBit.exe", true, nil)
	w.ok(err)
	put(t, w.c.MainDir, "Mods/aircraft/F-16C/a.lua", "original", now.Add(2*time.Hour))
	os.RemoveAll(osPath(w.c.SavedDir, "Mods/tech/PoBit"))
	d, err = w.SetupEnd(n, false)
	w.ok(err)
	if d != (SetupDone{Changed: 1, Removed: 1, Name: n, Unsure: true}) {
		t.Fatalf("%+v", d)
	}
	w.ok(w.Enable("Otro"))
	// The folder of the first download stays when there is a second one.
	first := w.SetupFolder(n)
	n2, err := w.KeepSetup(z, nil, "f-16v-pobit", "Otro nombre", "3.5.3")
	w.ok(err)
	if n2 != n || len(w.Setups()) != 1 || !isDir(first) || w.SetupFolder(n) == first {
		t.Fatal(n2, first, w.SetupFolder(n))
	}
	w.ok(w.SetupForget(n))
	if len(w.Setups()) != 0 || !isDir(first) {
		t.Fatal("forget")
	}
}

func TestSetupSecondDownloadSameVersion(t *testing.T) {
	w := newWorld(t)
	for i := 0; i < 12; i++ {
		_, err := w.KeepSetup(zipOf(t, filepath.Join(w.dir, "a.zip"), "setup.exe"), nil, "x", "X", "1")
		w.ok(err)
	}
	if l, _ := os.ReadDir(filepath.Join(w.dir, "lib", "Instaladores")); len(l) != 12 {
		t.Fatal(len(l))
	}
}

func TestSetupForgetInstalledKeepsAll(t *testing.T) {
	w := newWorld(t)
	exe := filepath.Join(w.dir, "dl", "HMD-Installer.exe")
	put(t, w.dir, "dl/HMD-Installer.exe", "x", old)
	n, err := w.KeepSetup(exe, nil, "", "HMD-Installer", "")
	w.ok(err)
	_, _, err = w.SetupBegin(n, "HMD-Installer.exe", true, nil)
	w.ok(err)
	if err := w.SetupForget(n); err == nil {
		t.Fatal("forgotten while open")
	}
	put(t, w.c.MainDir, "Mods/x.lua", "x", time.Now())
	_, err = w.SetupEnd(n, true)
	w.ok(err)
	dir := w.SetupFolder(n)
	w.ok(w.SetupForget(n))
	if !isDir(dir) || !exists(osPath(w.c.MainDir, "Mods/x.lua")) || !exists(exe) {
		t.Fatal("something was deleted")
	}
}

func TestSetupTrouble(t *testing.T) {
	w := newWorld(t)
	if _, err := w.KeepSetup(zipOf(t, filepath.Join(w.dir, "a.zip"), "leeme.txt"), nil, "x", "X", ""); err == nil || err.Error() != "setup-none" {
		t.Fatal(err)
	}
	n, err := w.KeepSetup(zipOf(t, filepath.Join(w.dir, "b.zip"), "Install.bat"), nil, "x", "X", "")
	w.ok(err)
	w.Running = func() string { return "DCS.exe" }
	if _, _, err := w.SetupBegin(n, "Install.bat", true, nil); err == nil {
		t.Fatal("with DCS open")
	}
	w.Running = func() string { return "" }
	// A program that never opened leaves nothing half way.
	_, _, err = w.SetupBegin(n, "Install.bat", true, nil)
	w.ok(err)
	w.ok(w.SetupCancel(n))
	if w.view(n).Open || w.hunting() != nil {
		t.Fatal("still open")
	}
	// DCS is updated in between.
	_, _, err = w.SetupBegin(n, "Install.bat", true, nil)
	w.ok(err)
	put(t, w.c.MainDir, "autoupdate.cfg", `{ "version": "2.9.35.1" }`, time.Now())
	if _, err = w.SetupEnd(n, true); err == nil || !strings.HasPrefix(err.Error(), "setup-dcs") || w.view(n).Open || w.view(n).Files != 0 {
		t.Fatal(err, w.view(n))
	}
	// The note is lost.
	_, _, err = w.SetupBegin(n, "Install.bat", true, nil)
	w.ok(err)
	os.Remove(w.photoPath())
	if _, err = w.SetupEnd(n, true); err == nil || !strings.HasPrefix(err.Error(), "setup-lost") || w.view(n).Open {
		t.Fatal(err)
	}
}

// The window reads the length of every list: none can be null. An archive with only a program has no parts.
func TestOnlyProgramHasNoNulls(t *testing.T) {
	w := newWorld(t)
	s, err := w.Stage(zipOf(t, filepath.Join(w.dir, "F-16V PoBIT.zip"), "F16V-PoBit.exe"), "")
	w.ok(err)
	b, _ := json.Marshal(s.Proposal())
	if p := s.Proposal(); p.Problem != "installer" || p.Parts == nil || p.IDs == nil || p.Top == nil {
		t.Fatal(string(b))
	}
	s.Drop()
}

// everything lists what is in DCS, with what it says.
func (w *world) everything() map[string]string {
	out := map[string]string{}
	for _, root := range []string{w.c.SavedDir, w.c.MainDir} {
		filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err == nil {
				if d.IsDir() {
					out[p] = "/"
				} else {
					b, _ := os.ReadFile(p)
					st, _ := d.Info()
					out[p] = string(b) + st.ModTime().UTC().Format(" 20060102150405")
				}
			}
			return nil
		})
	}
	return out
}

func (w *world) like(what string, want map[string]string) {
	w.t.Helper()
	got := w.everything()
	for k, v := range want {
		if got[k] != v {
			w.t.Fatalf("%s: %s is %q and was %q", what, k, got[k], v)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			w.t.Fatalf("%s: %s is new", what, k)
		}
	}
}

const cockpit = "Mods/aircraft/F-16C/"

var forViper = []string{"F-16C Viper"}

func pobit(t *testing.T, w *world) string {
	put(t, w.c.MainDir, cockpit+"a.lua", "original", old)
	put(t, w.c.MainDir, cockpit+"Shapes/b.edm", "original b", old)
	put(t, w.c.MainDir, "Mods/aircraft/FA-18C/a.lua", "hornet", old)
	put(t, w.c.MainDir, "Bazar/World/c.dds", "original c", old)
	put(t, w.c.MainDir, "autoupdate.cfg", `{ "version": "2.9.34.1" }`, old)
	n, err := w.KeepSetup(zipOf(t, filepath.Join(w.dir, "dl", "P.zip"), "P.exe"), nil, "f-16v-pobit", "PoBIT", "3.5.3")
	w.ok(err)
	return n
}

// install does what its program would.
func install(t *testing.T, w *world, v string) {
	put(t, w.c.MainDir, cockpit+"a.lua", "changed "+v, time.Now())
	put(t, w.c.MainDir, cockpit+"nuevo/n.dll", "new "+v, time.Now())
	put(t, w.c.MainDir, "LEEME.txt", "read me", time.Now())
	put(t, w.c.SavedDir, "Mods/tech/PoBit/entry.lua", "e "+v, time.Now())
}

func (w *world) run(n string, had, installed bool, do func()) SetupDone {
	w.t.Helper()
	_, _, err := w.SetupBegin(n, "P.exe", had, forViper)
	w.ok(err)
	do()
	d, err := w.SetupEnd(n, installed)
	w.ok(err)
	if exists(w.copiesDir()) || exists(w.photoPath()) || w.openSetup() != nil {
		w.t.Fatal("leftovers")
	}
	return d
}

func TestSetupSwitch(t *testing.T) {
	w := newWorld(t)
	n := pobit(t, w)
	clean := w.everything()
	d := w.run(n, false, true, func() { install(t, w, "1") })
	if !d.Switch || d.Missing != 0 || d.Files != 4 {
		t.Fatalf("%+v", d)
	}
	with := w.everything()
	v := w.view(n)
	if !v.Switch || !v.On || v.Files != 4 || v.Main != 3 {
		t.Fatalf("%+v", v)
	}
	for i := 0; i < 2; i++ {
		w.ok(w.Disable(n))
		w.like("off", clean)
		w.ok(w.Enable(n))
		w.like("on", with)
	}
	// Off, its program is not opened, and the mod is not deleted as if it were any other.
	w.ok(w.Disable(n))
	if _, _, err := w.SetupBegin(n, "P.exe", false, forViper); err == nil || !strings.HasPrefix(err.Error(), "setup-off") {
		t.Fatal(err)
	}
	if err := w.Delete(n); err == nil {
		t.Fatal("deleted")
	}
	if err := w.SetupForget(n); err == nil {
		t.Fatal("forgotten")
	}
	w.ok(w.Enable(n))
	// It updates itself and touches one more file of the same aircraft.
	d = w.run(n, false, true, func() {
		install(t, w, "2 longer")
		put(t, w.c.MainDir, cockpit+"Shapes/b.edm", "changed b", time.Now())
	})
	if !d.Switch || d.Files != 5 {
		t.Fatalf("%+v", d)
	}
	with = w.everything()
	w.ok(w.Disable(n))
	w.like("off after update", clean)
	w.ok(w.Enable(n))
	w.like("on after update", with)
	// Opened and closed without doing anything.
	if d = w.run(n, false, true, func() {}); !d.Switch || d.Files != 5 {
		t.Fatalf("%+v", d)
	}
	w.like("nothing", with)
	// Its program puts a file back by itself: from then on it is only of DCS.
	d = w.run(n, false, true, func() { put(t, w.c.MainDir, cockpit+"Shapes/b.edm", "original b", time.Now()) })
	if !d.Switch || d.Files != 4 {
		t.Fatalf("%+v", d)
	}
	// Uninstalled with its program, which gets a file wrong and leaves another behind.
	d = w.run(n, false, false, func() {
		put(t, w.c.MainDir, cockpit+"a.lua", "an older original", time.Now())
		os.RemoveAll(osPath(w.c.SavedDir, "Mods/tech/PoBit"))
	})
	got := w.everything()
	if d.Files != 0 || w.view(n).Switch || w.layerAny(n) || exists(filepath.Join(w.c.LibMain, n)) {
		t.Fatalf("%+v %+v", d, w.view(n))
	}
	for k, x := range clean {
		if strings.HasSuffix(k, "b.edm") {
			x = got[k][:10] // same content, another date
			if x != "original b" {
				t.Fatal(got[k])
			}
			continue
		}
		if got[k] != x {
			t.Fatalf("uninstalled: %s is %q and was %q", k, got[k], x)
		}
	}
	w.ok(w.SetupForget(n))
}

// It was there from before the manager: no switch until it is uninstalled and put in again.
func TestSetupSwitchAlreadyIn(t *testing.T) {
	w := newWorld(t)
	n := pobit(t, w)
	clean := w.everything()
	install(t, w, "1")
	d := w.run(n, true, true, func() { install(t, w, "2") })
	if d.Switch || w.view(n).Switch || !w.view(n).Dirty {
		t.Fatalf("%+v", d)
	}
	d = w.run(n, false, false, func() {
		put(t, w.c.MainDir, cockpit+"a.lua", "original", old)
		os.RemoveAll(osPath(w.c.MainDir, cockpit+"nuevo"))
		os.Remove(osPath(w.c.MainDir, "LEEME.txt"))
		os.RemoveAll(osPath(w.c.SavedDir, "Mods"))
	})
	if !d.Unsure || d.Files != 0 || w.view(n).Dirty {
		t.Fatalf("%+v %+v", d, w.view(n))
	}
	if d = w.run(n, false, true, func() { install(t, w, "2") }); !d.Switch {
		t.Fatalf("%+v", d)
	}
	w.ok(w.Disable(n))
	w.like("off", clean)
}

// A file nobody thought of: no switch the first time, but it is remembered for the second.
func TestSetupSwitchLearns(t *testing.T) {
	w := newWorld(t)
	n := pobit(t, w)
	clean := w.everything()
	do := func() { install(t, w, "1"); put(t, w.c.MainDir, "Bazar/World/c.dds", "changed c", time.Now()) }
	d := w.run(n, false, true, do)
	if d.Switch || d.Missing != 1 {
		t.Fatalf("%+v", d)
	}
	if err := w.Enable(n); err == nil {
		t.Fatal("switched without originals")
	}
	w.run(n, false, false, func() {
		put(t, w.c.MainDir, cockpit+"a.lua", "original", old)
		put(t, w.c.MainDir, "Bazar/World/c.dds", "original c", old)
		os.RemoveAll(osPath(w.c.MainDir, cockpit+"nuevo"))
		os.Remove(osPath(w.c.MainDir, "LEEME.txt"))
		os.RemoveAll(osPath(w.c.SavedDir, "Mods"))
	})
	w.like("uninstalled", clean)
	if d = w.run(n, false, true, do); !d.Switch {
		t.Fatalf("%+v", d)
	}
	w.ok(w.Disable(n))
	w.like("off", clean)
}

// With a switch, it updates itself and changes a file whose original nobody has: it can't be left half way.
func TestSetupPart(t *testing.T) {
	w := newWorld(t)
	n := pobit(t, w)
	clean := w.everything()
	w.run(n, false, true, func() { install(t, w, "1") })
	d := w.run(n, false, true, func() { put(t, w.c.MainDir, "Bazar/World/c.dds", "changed c", time.Now()) })
	if d.Switch || !w.view(n).Part || d.Missing != 1 {
		t.Fatalf("%+v %+v", d, w.view(n))
	}
	with := w.everything()
	if err := w.Disable(n); err == nil || !strings.HasPrefix(err.Error(), "setup-part") {
		t.Fatal(err)
	}
	w.ok(w.PauseMain())
	w.like("still whole", with)
	w.run(n, false, false, func() { put(t, w.c.MainDir, "Bazar/World/c.dds", "original c", old) })
	w.like("uninstalled", clean)
}

// After an update of DCS, neither its files nor the originals are good.
func TestSetupSwitchAfterPatch(t *testing.T) {
	w := newWorld(t)
	n := pobit(t, w)
	w.run(n, false, true, func() { install(t, w, "1") })
	w.ok(w.PauseMain())
	put(t, w.c.MainDir, cockpit+"a.lua", "original of 35", time.Now())
	put(t, w.c.MainDir, "autoupdate.cfg", `{ "version": "2.9.35.1" }`, time.Now())
	patched := w.everything()
	if err := w.Enable(n); err == nil || !strings.HasPrefix(err.Error(), "setup-stale") {
		t.Fatal(err)
	}
	w.ok(w.ResumeMain())
	w.like("resume", patched)
	if d := w.run(n, false, true, func() { install(t, w, "2") }); !d.Switch {
		t.Fatalf("%+v", d)
	}
	w.ok(w.Disable(n))
	w.like("off", patched)
	w.ok(w.Enable(n))
	// This time without taking it out first.
	put(t, w.c.MainDir, cockpit+"a.lua", "original of 36", time.Now().Add(time.Hour))
	put(t, w.c.MainDir, "autoupdate.cfg", `{ "version": "2.9.36.1" }`, time.Now())
	if err := w.Repair(n); err == nil {
		t.Fatal("old files over the new ones")
	}
	if d := w.run(n, false, true, func() { install(t, w, "3") }); d.Switch {
		t.Fatalf("%+v", d)
	}
}

// A mod of the library with the same name is another mod.
func TestSetupSwitchSameName(t *testing.T) {
	w := newWorld(t)
	n := pobit(t, w)
	put(t, w.c.LibMain, n+"/Mods/x.lua", "mine", old)
	d := w.run(n, false, true, func() { install(t, w, "1") })
	if !d.Switch || d.Name == n || !exists(filepath.Join(w.c.LibMain, n, "Mods", "x.lua")) {
		t.Fatalf("%+v", d)
	}
	w.ok(w.Disable(d.Name))
	w.ok(w.Enable(n))
}

// Another mod is on over the same file.
func TestSetupSwitchClash(t *testing.T) {
	w := newWorld(t)
	n := pobit(t, w)
	put(t, w.c.LibMain, "Cabina/"+cockpit+"a.lua", "mine", old)
	w.ok(w.Enable("Cabina"))
	if d := w.run(n, false, true, func() { install(t, w, "1") }); d.Switch || !d.Clash {
		t.Fatalf("%+v", d)
	}
}

// It can't write in the library: the player tries again, and nothing has been lost.
func TestSetupSwitchCutShort(t *testing.T) {
	w := newWorld(t)
	n := pobit(t, w)
	clean := w.everything()
	_, _, err := w.SetupBegin(n, "P.exe", false, forViper)
	w.ok(err)
	install(t, w, "1")
	good := w.cfg.LibMain
	w.cfg.LibMain = filepath.Join(put2(t, w.dir, "file"), "x")
	if _, err := w.SetupEnd(n, true); err == nil {
		t.Fatal("no error")
	}
	w.cfg.LibMain = good
	e, err := Open(filepath.Join(w.dir, "app"))
	w.ok(err)
	e.Running = w.Running
	w.Engine = e
	d, err := w.SetupEnd(n, true)
	w.ok(err)
	if !d.Switch {
		t.Fatalf("%+v", d)
	}
	w.ok(w.Disable(n))
	w.like("off", clean)
}

func put2(t *testing.T, dir, name string) string {
	put(t, dir, name, "x", old)
	return filepath.Join(dir, name)
}

// authorKeeps leaves in the folder of the installer what PoBIT does: copies of the originals, and a note of each.
func authorKeeps(t *testing.T, w *world, n string, notes bool, files map[string]string) {
	dir := w.SetupFolder(n) + "/F16V-PoBit"
	list := map[string]any{}
	for p, body := range files {
		k := strings.ToLower(p)
		put(t, dir, "Repository/Backups/GameOriginals/31f/"+k+".Back up", body, old)
		put(t, dir, "Repository/CORE/files/"+p, "changed 1", old) // what it installs
		list[k] = map[string]any{"original": fileSum(filepath.Join(dir, "Repository/Backups/GameOriginals/31f", k+".Back up"))}
	}
	if notes {
		b, _ := json.Marshal(map[string]any{"root": w.c.MainDir, "files": list})
		put(t, dir, "Software/Records/Installations/31f/state.json", string(b), old)
	}
}

func TestSetupAuthorCopies(t *testing.T) {
	for _, notes := range []bool{true, false} {
		w := newWorld(t)
		n := pobit(t, w)
		clean := w.everything()
		d := w.run(n, false, true, func() {
			install(t, w, "1")
			put(t, w.c.MainDir, "Bazar/World/c.dds", "changed c", time.Now())
		})
		if d.Switch || d.Missing != 1 {
			t.Fatalf("%+v", d)
		}
		with := w.everything()
		// Nothing of its author's yet.
		if d, err := w.GiveSwitch(n); err != nil || d.Switch || d.Missing != 1 {
			t.Fatal(d, err)
		}
		// One that is not of the right size is not the original.
		authorKeeps(t, w, n, false, map[string]string{"Bazar/World/c.dds": "another size"})
		if d, err := w.GiveSwitch(n); err != nil || d.Switch || d.Missing != 1 {
			t.Fatal(d, err)
		}
		authorKeeps(t, w, n, notes, map[string]string{"Bazar/World/c.dds": "original c"})
		d, err := w.GiveSwitch(n)
		w.ok(err)
		if !d.Switch || exists(filepath.Join(w.c.BackupDir, "_originales", n)) {
			t.Fatalf("%+v", d)
		}
		w.like("nothing moves", with)
		w.ok(w.Disable(n))
		w.like("off", clean)
		w.ok(w.Enable(n))
		w.like("on", with)
	}
}

func TestSetupAuthorCopiesDontMatch(t *testing.T) {
	w := newWorld(t)
	n := pobit(t, w)
	w.run(n, false, true, func() {
		install(t, w, "1")
		put(t, w.c.MainDir, "Bazar/World/c.dds", "changed c", time.Now())
	})
	// Same size, but not what its author noted.
	authorKeeps(t, w, n, true, map[string]string{"Bazar/World/c.dds": "original c"})
	put(t, w.SetupFolder(n), "F16V-PoBit/Repository/Backups/GameOriginals/31f/bazar/world/c.dds.Back up", "originaL X", old)
	if d, err := w.GiveSwitch(n); err != nil || d.Switch || d.Missing != 1 {
		t.Fatal(d, err)
	}
	// Changed since, outside the manager.
	put(t, w.c.MainDir, "Bazar/World/c.dds", "changed again", time.Now())
	if _, err := w.GiveSwitch(n); err == nil || !strings.HasPrefix(err.Error(), "setup-moved") {
		t.Fatal(err)
	}
	// After a patch, what there is belongs to another DCS.
	put(t, w.c.MainDir, "autoupdate.cfg", `{ "version": "2.9.35.1" }`, time.Now())
	if _, err := w.GiveSwitch(n); err == nil || !strings.HasPrefix(err.Error(), "setup-stale") {
		t.Fatal(err)
	}
}

// update keeps the installer of a new version, which comes in a folder of its own.
func update(t *testing.T, w *world, v string) {
	_, err := w.KeepSetup(zipOf(t, filepath.Join(w.dir, "dl", v+".zip"), "P.exe"), nil, "f-16v-pobit", "PoBIT", v)
	w.ok(err)
}

// The installer of a new version knows nothing of the files of the one before, and expects the ones of DCS.
func TestSetupUpdateStartsFromTheOriginals(t *testing.T) {
	for _, on := range []bool{true, false} {
		w := newWorld(t)
		n := pobit(t, w)
		clean := w.everything()
		w.run(n, false, true, func() {
			install(t, w, "1")
			put(t, w.c.MainDir, cockpit+"only-v1.lua", "v1", time.Now())
		})
		with := w.everything()
		if !on {
			w.ok(w.Disable(n))
		}
		update(t, w, "3.5.5")
		if v := w.view(n); !v.Swaps || !v.Another || v.On != on {
			t.Fatalf("%+v", v)
		}
		// It fails, and nothing gets in: the one before can be turned on again.
		d := w.run(n, false, false, func() { w.like("the installer finds DCS as it was", clean) })
		if !d.Before || !w.view(n).Switch || w.view(n).On {
			t.Fatalf("%+v %+v", d, w.view(n))
		}
		w.like("nothing got in", clean)
		w.ok(w.Enable(n))
		w.like("the one before", with)
		// The same, but saying yes.
		if d = w.run(n, false, true, func() {}); d.Files != 0 || !w.view(n).Swaps {
			t.Fatalf("%+v", d)
		}
		// Now it does.
		d = w.run(n, false, true, func() { install(t, w, "2 longer") })
		if v := w.view(n); !d.Switch || d.Files != 4 || v.Swaps || v.Another || !v.On {
			t.Fatalf("%+v %+v", d, v)
		}
		with = w.everything()
		w.ok(w.Disable(n))
		w.like("off", clean)
		// From here on it is the same installer, so the mod has to be on.
		if _, _, err := w.SetupBegin(n, "P.exe", false, forViper); err == nil || !strings.HasPrefix(err.Error(), "setup-off") {
			t.Fatal(err)
		}
		w.ok(w.Enable(n))
		w.like("on", with)
	}
}

// The new version changes a file whose original is not known: it has no switch, and the old copy can't go on top.
func TestSetupUpdateWithoutSwitch(t *testing.T) {
	w := newWorld(t)
	n := pobit(t, w)
	w.run(n, false, true, func() { install(t, w, "1") })
	update(t, w, "3.5.5")
	d := w.run(n, false, true, func() {
		install(t, w, "2")
		put(t, w.c.MainDir, "Bazar/World/c.dds", "changed c", time.Now())
	})
	if v := w.view(n); d.Switch || d.Missing != 1 || v.Switch || v.Files != 5 || v.Another || exists(filepath.Join(w.c.LibMain, n)) {
		t.Fatalf("%+v %+v", d, v)
	}
	// An update over one without a switch opens as it is, and says so.
	update(t, w, "3.5.6")
	if v := w.view(n); !v.Another || v.Swaps {
		t.Fatalf("%+v", v)
	}
}

// The one before can be deleted when the update never got in.
func TestSetupUpdateDeleteTheOneBefore(t *testing.T) {
	w := newWorld(t)
	n := pobit(t, w)
	w.run(n, false, true, func() { install(t, w, "1") })
	update(t, w, "3.5.5")
	if err := w.Delete(n); err == nil {
		t.Fatal("deleted while on")
	}
	w.run(n, false, false, func() {})
	w.ok(w.Delete(n))
	if v := w.view(n); v.Switch || v.Another || v.Files != 0 {
		t.Fatalf("%+v", v)
	}
	w.ok(w.SetupForget(n))
}

func TestOwnProgramIsNoMod(t *testing.T) {
	for name, own := range map[string]bool{"ModhangarManager.exe": true, "ModhangarManager-1.0.0.zip": true, "ModhangarManager (1).exe": true, "Modhangar Manager.exe": true, "F16V-PoBit.exe": false, "Hangar.zip": false, "ModhangarManagerSkins.zip": false} {
		if IsOwn(filepath.Join("x", name)) != own {
			t.Error(name)
		}
	}
	w := newWorld(t)
	s, err := w.Stage(zipOf(t, filepath.Join(w.dir, "renamed.zip"), "ModhangarManager.exe"), "")
	w.ok(err)
	if !s.Own() {
		t.Fatal("taken for a mod")
	}
	s.Drop()
	put(t, w.dir, "ModhangarManager.exe", "x", old)
	if _, err := w.KeepSetup(filepath.Join(w.dir, "ModhangarManager.exe"), nil, "", "ModhangarManager", ""); err == nil || !strings.HasPrefix(err.Error(), "own-app") {
		t.Fatal(err)
	}
}

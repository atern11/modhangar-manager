package core

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

var old = time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC)

func put(t testing.TB, root, rel, body string, at time.Time) {
	t.Helper()
	p := osPath(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(p, at, at)
}

func tree(root string) string {
	var out []string
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || p == root {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			out = append(out, rel+"/")
		} else {
			b, _ := os.ReadFile(p)
			out = append(out, rel+"="+string(b))
		}
		return nil
	})
	sort.Strings(out)
	return strings.Join(out, "\n")
}

type world struct {
	*Engine
	t   testing.TB
	dir string
	c   Config
}

func newWorld(t testing.TB) *world {
	d := t.TempDir()
	c := Config{SavedDir: filepath.Join(d, "SG", "DCS"), MainDir: filepath.Join(d, "game"), LibSaved: filepath.Join(d, "lib", "saved"), LibMain: filepath.Join(d, "lib", "main"), BackupDir: filepath.Join(d, "lib", "backup"), Ready: true}
	os.MkdirAll(filepath.Join(c.SavedDir, "Config"), 0o755)
	put(t, c.MainDir, "bin/DCS.exe", "exe", old)
	put(t, c.MainDir, "autoupdate.cfg", `{ "version": "2.9.34.1" }`, old)
	e, err := Open(filepath.Join(d, "app"))
	if err != nil {
		t.Fatal(err)
	}
	e.Running = func() string { return "" }
	w := &world{e, t, d, c}
	w.ok(e.SetConfig(c))
	return w
}

func (w *world) ok(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) is(got, want string) {
	w.t.Helper()
	if got != want {
		w.t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

// settled reads the tree until it is the expected one, for two seconds at most: other programs leave empty .tmp files
// for an instant. Only those are waited for; anything else, or one that stays, is a failure.
func settled(root, want string) string {
	for i := 0; ; i++ {
		got := tree(root)
		if got == want || i > 40 {
			return got
		}
		have := map[string]bool{}
		for _, l := range strings.Split(want, "\n") {
			have[l] = true
		}
		for _, l := range strings.Split(got, "\n") {
			if !have[l] && !strings.HasSuffix(strings.ToLower(l), ".tmp=") {
				return got
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestForeignTmpDoesNotLeaveFolders(t *testing.T) {
	w := newWorld(t)
	put(t, w.c.LibMain, "M/Mods/d/e", "e", old)
	w.ok(w.Enable("M"))
	p := osPath(w.c.MainDir, "Mods/d/E.tmp")
	put(t, w.c.MainDir, "Mods/d/E.tmp", "", old)
	go func() { time.Sleep(300 * time.Millisecond); os.Remove(p) }()
	w.ok(w.Disable("M"))
	if exists(osPath(w.c.MainDir, "Mods")) {
		t.Fatal(tree(w.c.MainDir))
	}
	w.ok(w.Enable("M"))
	put(t, w.c.MainDir, "Mods/d/notes.txt", "mine", old)
	w.ok(w.Disable("M"))
	w.is(settled(filepath.Join(w.c.MainDir, "Mods"), "d/\nd/notes.txt=mine"), "d/\nd/notes.txt=mine")
}

func (w *world) code(err error, code string) {
	w.t.Helper()
	var k *Err
	if !errors.As(err, &k) || k.Code != code {
		w.t.Fatalf("got %v, want %s", err, code)
	}
}

func (w *world) reopen() {
	w.t.Helper()
	e, err := Open(filepath.Join(w.dir, "app"))
	w.ok(err)
	e.Running = func() string { return "" }
	w.Engine = e
}

func TestOnOffRestoresEverything(t *testing.T) {
	w := newWorld(t)
	put(t, w.c.MainDir, "Bazar/tex/a.dds", "original a", old)
	put(t, w.c.LibMain, "Mod/Bazar/tex/a.dds", "mod a", old.Add(time.Hour))
	put(t, w.c.LibMain, "Mod/Bazar/new/deep/b.dds", "mod b", old)
	put(t, w.c.LibMain, "Mod/README.txt", "hi", old)
	before := tree(w.c.MainDir)
	w.ok(w.Enable("Mod"))
	if s := tree(w.c.MainDir); !strings.Contains(s, "a.dds=mod a") || !strings.Contains(s, "b.dds=mod b") || strings.Contains(s, "README") {
		t.Fatal(s)
	}
	w.reopen()
	w.ok(w.Disable("Mod"))
	w.is(settled(w.c.MainDir, before), before)
	if len(w.st.Originals[Main]) != 0 || strings.Contains(tree(w.c.BackupDir), "=") {
		t.Fatal("backups left", tree(w.c.BackupDir))
	}
}

func TestOverlapsAnyOrder(t *testing.T) {
	names := []string{"A", "B", "C"}
	perms := [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for _, p := range perms {
		w := newWorld(t)
		put(t, w.c.MainDir, "Mods/x/f.lua", "orig", old)
		for i, n := range names {
			put(t, w.c.LibMain, n+"/Mods/x/f.lua", "from "+n+strings.Repeat("!", i), old.Add(time.Duration(i+1)*time.Hour))
			put(t, w.c.LibMain, n+"/Mods/y/shared.lua", "shared "+n+strings.Repeat("!", i), old)
			put(t, w.c.LibMain, n+"/Mods/y/"+n+".lua", n, old)
		}
		before := tree(w.c.MainDir)
		for _, n := range names {
			w.ok(w.Enable(n))
		}
		on := map[string]bool{"A": true, "B": true, "C": true}
		for _, i := range p {
			w.ok(w.Disable(names[i]))
			delete(on, names[i])
			top := ""
			for _, n := range names {
				if on[n] {
					top = n
				}
			}
			s := tree(w.c.MainDir)
			if top != "" && (!strings.Contains(s, "f.lua=from "+top) || !strings.Contains(s, "shared.lua=shared "+top)) {
				t.Fatalf("order %v, top %s:\n%s", p, top, s)
			}
		}
		w.is(settled(w.c.MainDir, before), before)
	}
}

func TestClashesAndRaise(t *testing.T) {
	w := newWorld(t)
	put(t, w.c.LibSaved, "A/Mods/tech/s/f", "a", old)
	put(t, w.c.LibSaved, "B/Mods/tech/s/f", "bb", old)
	w.ok(w.Enable("A"))
	p, err := w.PlanFor("B")
	w.ok(err)
	if len(p.Clashes) != 1 || p.Clashes[0].Mod != "A" || p.Replaces != 0 {
		t.Fatal(p)
	}
	w.ok(w.Enable("B"))
	w.ok(w.Raise("A"))
	w.is(settled(filepath.Join(w.c.SavedDir, "Mods", "tech"), "s/\ns/f=a"), "s/\ns/f=a")
	l, _ := w.Library()
	if !l[1].Clashes[0].Wins || l[0].Clashes[0].Wins {
		t.Fatal(l)
	}
}

func TestDCSUpdateIsNeverUndone(t *testing.T) {
	w := newWorld(t)
	put(t, w.c.MainDir, "Mods/f.lua", "v1", old)
	put(t, w.c.LibMain, "M/Mods/f.lua", "mod", old)
	put(t, w.c.LibMain, "M/Mods/g.lua", "g", old)
	w.ok(w.Enable("M"))
	put(t, w.c.MainDir, "Mods/f.lua", "version 2", old.Add(240*time.Hour))
	if d := w.Check()["M"]; d.Changed != 1 || d.Missing != 0 {
		t.Fatal(d)
	}
	// Off without repairing: the update's file stays.
	w.ok(w.Disable("M"))
	w.is(settled(filepath.Join(w.c.MainDir, "Mods"), "f.lua=version 2"), "f.lua=version 2")
	// On, updated, repaired, off: back to the updated one, not the first.
	w.ok(w.Enable("M"))
	put(t, w.c.MainDir, "Mods/f.lua", "version three", old.Add(480*time.Hour))
	os.Remove(osPath(w.c.MainDir, "Mods/g.lua"))
	w.ok(w.Repair("M"))
	w.is(settled(filepath.Join(w.c.MainDir, "Mods"), "f.lua=mod\ng.lua=g"), "f.lua=mod\ng.lua=g")
	w.ok(w.Disable("M"))
	w.is(settled(filepath.Join(w.c.MainDir, "Mods"), "f.lua=version three"), "f.lua=version three")
}

func TestPlayerEditsAreKept(t *testing.T) {
	w := newWorld(t)
	put(t, w.c.LibSaved, "M/Mods/aircraft/X/options.lua", "default", old)
	w.ok(w.Enable("M"))
	put(t, w.c.SavedDir, "Mods/aircraft/X/options.lua", "my settings", time.Now())
	w.ok(w.Disable("M"))
	if s := tree(w.c.BackupDir); !strings.Contains(s, "options.lua=my settings") {
		t.Fatal(s)
	}
	if exists(filepath.Join(w.c.SavedDir, "Mods")) {
		t.Fatal("left folders")
	}
}

func TestPauseAndResume(t *testing.T) {
	w := newWorld(t)
	put(t, w.c.MainDir, "Mods/f", "o", old)
	put(t, w.c.LibMain, "A/Mods/f", "aa", old)
	put(t, w.c.LibMain, "B/Mods/f", "bbb", old)
	put(t, w.c.LibSaved, "S/Scripts/s.lua", "s", old)
	for _, n := range []string{"A", "S", "B"} {
		w.ok(w.Enable(n))
	}
	w.ok(w.PauseMain())
	w.is(strings.Join(w.onNames(), ","), "S")
	w.reopen()
	w.ok(w.ResumeMain())
	w.is(settled(filepath.Join(w.c.MainDir, "Mods"), "f=bbb"), "f=bbb")
	if len(w.st.Paused) != 0 {
		t.Fatal(w.st.Paused)
	}
}

func TestProfiles(t *testing.T) {
	w := newWorld(t)
	for _, n := range []string{"A", "B", "C"} {
		put(t, w.c.LibSaved, n+"/Scripts/"+n, n, old)
	}
	w.ok(w.Enable("A"))
	w.ok(w.Enable("B"))
	w.ok(w.SaveProfile("one"))
	w.ok(w.Disable("A"))
	w.ok(w.Enable("C"))
	m, err := w.ApplyProfile("ONE")
	w.ok(err)
	on := w.onNames()
	sort.Strings(on)
	w.is(strings.Join(on, ","), "A,B")
	if len(m) != 0 {
		t.Fatal(m)
	}
}

func TestRefusals(t *testing.T) {
	w := newWorld(t)
	put(t, w.c.LibSaved, "A/Scripts/a", "a", old)
	w.Running = func() string { return "DCS.exe" }
	w.code(w.Enable("A"), "dcs-open")
	w.Running = func() string { return "" }
	w.ok(w.Enable("A"))
	c := w.c
	c.LibSaved = filepath.Join(w.dir, "other")
	w.code(w.SetConfig(c), "mods-on")
	w.code(w.Delete("A"), "still-on")
	c = w.c
	w.ok(w.Disable("A"))
	c.LibSaved = filepath.Join(w.c.SavedDir, "Mods")
	w.code(w.SetConfig(c), "lib-inside")
	os.WriteFile(w.statePath(), []byte("{broken"), 0o644)
	if _, err := Open(filepath.Join(w.dir, "app")); err == nil {
		t.Fatal("opened with a broken state")
	}
}

// A failure half way must leave DCS as it was, and so must the program vanishing at any point.
func TestFailuresAndCrashesEverywhere(t *testing.T) {
	for _, mode := range []string{"fail", "crash"} {
		for _, op := range []string{"on", "off"} {
			for at := 1; at < 14; at++ {
				w := newWorld(t)
				put(t, w.c.MainDir, "Mods/a", "orig a", old)
				put(t, w.c.MainDir, "Mods/b", "orig b", old)
				put(t, w.c.MainDir, "Mods/same", "SAME", old) // the mod brings the very same file
				put(t, w.c.LibMain, "Under/Mods/b", "under b!", old)
				put(t, w.c.LibMain, "Under/Mods/c", "under c", old)
				for _, f := range []string{"a", "b", "c", "d/e"} {
					put(t, w.c.LibMain, "Top/Mods/"+f, "top "+f+" longer", old)
				}
				put(t, w.c.LibMain, "Top/Mods/same", "SAME", old)
				clean := tree(w.c.MainDir)
				w.ok(w.Enable("Under"))
				off := tree(w.c.MainDir)
				if op == "off" {
					w.ok(w.Enable("Top"))
				}
				n := 0
				hit := false
				w.fault = func(string) error {
					if n++; n == at {
						hit = true
						if mode == "crash" {
							return errCrash
						}
						return errors.New("disk trouble")
					}
					return nil
				}
				var err error
				if op == "on" {
					err = w.Enable("Top")
				} else {
					err = w.Disable("Top")
				}
				if !hit {
					w.fault = nil
					w.ok(err)
					if op == "on" {
						w.ok(w.Disable("Top"))
					}
				} else if err == nil {
					t.Fatal("no error")
				}
				w.fault = nil
				w.reopen()
				_, err = w.Recover()
				w.ok(err)
				if got := settled(w.c.MainDir, off); got != off {
					t.Fatalf("%s %s at %d:\n%s\nwant\n%s", mode, op, at, got, off)
				}
				w.ok(w.Disable("Under"))
				w.is(settled(w.c.MainDir, clean), clean)
			}
		}
	}
}

// Thousands of random moves against a simple model of what should be on disk.
func TestRandomMoves(t *testing.T) {
	seeds := 60
	for seed := 0; seed < seeds; seed++ {
		r := rand.New(rand.NewSource(int64(seed)))
		w := newWorld(t)
		base := map[string]string{}
		for i := 0; i < 6; i++ {
			f := fmt.Sprintf("Mods/d%d/f%d", i%2, i)
			base[f] = "orig" + f
			put(t, w.c.MainDir, f, base[f], old)
		}
		mods := map[string]map[string]string{}
		for m := 0; m < 5; m++ {
			n := fmt.Sprintf("M%d", m)
			mods[n] = map[string]string{}
			for i := 0; i < 10; i++ {
				if r.Intn(2) == 0 {
					f := fmt.Sprintf("Mods/d%d/f%d", i%2, i)
					body := n + f + strings.Repeat("x", m+1)
					mods[n][f] = body
					put(t, w.c.LibMain, n+"/"+f, body, old.Add(time.Duration(m)*time.Hour))
				}
			}
			mods[n]["Mods/own/"+n] = n
			put(t, w.c.LibMain, n+"/Mods/own/"+n, n, old)
		}
		var on []string
		ver := 0
		for step := 0; step < 40; step++ {
			n := fmt.Sprintf("M%d", r.Intn(5))
			at := -1
			for i, x := range on {
				if x == n {
					at = i
				}
			}
			switch k := r.Intn(10); {
			case k < 7 && at < 0:
				w.ok(w.Enable(n))
				on = append(on, n)
			case k < 7:
				w.ok(w.Disable(n))
				on = append(on[:at:at], on[at+1:]...)
			case k == 7:
				w.reopen()
			case k == 8 && at >= 0:
				w.ok(w.Raise(n))
				on = append(append(on[:at:at], on[at+1:]...), n)
			case k == 9:
				// DCS updates a file; every mod is then repaired.
				f := fmt.Sprintf("Mods/d%d/f%d", 0, 2*r.Intn(3))
				ver++
				base[f] = fmt.Sprintf("update %d of %s %s", ver, f, strings.Repeat("u", ver))
				put(t, w.c.MainDir, f, base[f], old.Add(time.Duration(1000+ver)*time.Hour))
				for _, x := range on {
					w.ok(w.Repair(x))
				}
			}
			want := map[string]string{}
			for f, b := range base {
				want[f] = b
			}
			for _, x := range on {
				for f, b := range mods[x] {
					want[f] = b
				}
			}
			var lines []string
			dirs := map[string]bool{}
			for f, b := range want {
				lines = append(lines, strings.TrimPrefix(f, "Mods/")+"="+b)
				for d := filepath.ToSlash(filepath.Dir(f)); d != "Mods"; d = filepath.ToSlash(filepath.Dir(d)) {
					if !dirs[d] {
						dirs[d] = true
						lines = append(lines, strings.TrimPrefix(d, "Mods/")+"/")
					}
				}
			}
			sort.Strings(lines)
			w.is(settled(filepath.Join(w.c.MainDir, "Mods"), strings.Join(lines, "\n")), strings.Join(lines, "\n"))
			if len(w.Check()) != 0 {
				t.Fatal(w.Check())
			}
		}
	}
}

func TestSameCaseInsensitive(t *testing.T) {
	w := newWorld(t)
	put(t, w.c.LibSaved, "A/mods/tech/s/F.lua", "a", old)
	put(t, w.c.LibSaved, "B/Mods/Tech/S/f.lua", "b", old)
	w.ok(w.Enable("A"))
	p, _ := w.PlanFor("B")
	if len(p.Clashes) != 1 {
		t.Fatal(p)
	}
}

func TestAdopt(t *testing.T) {
	w := newWorld(t)
	put(t, w.c.SavedDir, "Mods/aircraft/A-4E-C/entry.lua", "self_ID = \"A-4E-C\"\ndeclare_plugin(self_ID, {\nversion = \"2.3\",", old)
	put(t, w.c.SavedDir, "Mods/aircraft/A-4E-C/README.md", "x", old)
	put(t, w.c.SavedDir, "Mods/aircraft/A-4E-C/Shapes/a.edm", "x", old)
	l := w.LooseMods()
	if len(l) != 1 || l[0].ID != "A-4E-C" {
		t.Fatal(l)
	}
	before := tree(w.c.SavedDir)
	n, err := w.Adopt(l[0].Path)
	w.ok(err)
	w.is(settled(w.c.SavedDir, before), before)
	if len(w.LooseMods()) != 0 {
		t.Fatal("still loose")
	}
	w.ok(w.Disable(n))
	if exists(filepath.Join(w.c.SavedDir, "Mods", "aircraft")) && exists(filepath.Join(w.c.SavedDir, "Mods", "aircraft", "A-4E-C")) {
		t.Fatal(tree(w.c.SavedDir))
	}
	w.ok(w.Enable(n))
	w.is(settled(w.c.SavedDir, before), before)
	if _, err := w.Adopt("../../x"); err == nil {
		t.Fatal("outside")
	}
}

func makeZip(t testing.TB, p string, files map[string]string) string {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	var names []string
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		f, _ := z.CreateHeader(&zip.FileHeader{Name: n, Method: zip.Deflate, Modified: old})
		f.Write([]byte(files[n]))
	}
	z.Close()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWhereThingsGo(t *testing.T) {
	entry := `self_ID = "X"`
	cases := []struct {
		name  string
		files map[string]string
		hint  Target
		want  string // target:dest kind on
	}{
		{"A-4E-C-v2.3.zip", map[string]string{"A-4E-C/entry.lua": entry + " make_flyable('a')", "A-4E-C/Sounds/x": "1", "A-4E-C/Liveries/x/description.lua": ""}, "", "saved:Mods/aircraft/A-4E-C plugin true"},
		{"pack.zip", map[string]string{"Pack-1.0/Mods/tech/SAM/entry.lua": entry, "Pack-1.0/README.md": "x", "Pack-1.0/docs/manual.pdf": "x"}, "", "saved: root true"},
		{"flat 1.2.zip", map[string]string{"entry.lua": entry, "Shapes/a.edm": "x"}, "", "saved:Mods/tech/flat plugin true"},
		{"tech.zip", map[string]string{"tech/SAM/entry.lua": entry}, "", "saved:Mods/tech/SAM plugin true"},
		{"tex.zip", map[string]string{"Bazar/World/t.dds": "x", "Mods/terrains/Caucasus/t": "x"}, Saved, "main: root true"},
		{"cockpit.zip", map[string]string{"Mods/aircraft/F-16C/Cockpit/t.dds": "x"}, "", "main: root true"},
		{"wrapped.zip", map[string]string{"Saved Games/DCS/Scripts/x.lua": "x", "DCS World/Scripts/y.lua": "y"}, "", "main: root true|saved: root true"},
		{"hook.zip", map[string]string{"Scripts/Hooks/h.lua": "x"}, Main, "saved: root true"},
		{"variants.zip", map[string]string{"Colour/Mods/aircraft/F/t": "x", "Mask/Mods/aircraft/F/t": "y"}, "", "main: root true|main: root false"},
		{"skin.zip", map[string]string{"My skin/description.lua": "x", "My skin/a.dds": "x"}, "", "saved:Liveries/?/My skin livery true"},
		{"skin2.zip", map[string]string{"FA-18C_hornet/VFA-1/description.lua": "x"}, "", "saved:Liveries/FA-18C_hornet/VFA-1 livery true"},
		{"mission.zip", map[string]string{"m/op.miz": "x", "m/read.pdf": "x"}, "", "saved:Missions/op.miz mission true"},
		{"prog.zip", map[string]string{"setup.exe": "x"}, "", "installer"},
		{"what.zip", map[string]string{"a.bin": "x"}, "", "unknown"},
	}
	for _, c := range cases {
		w := newWorld(t)
		s, err := w.Stage(makeZip(t, filepath.Join(w.dir, "dl", c.name), c.files), c.hint)
		w.ok(err)
		var got []string
		for _, p := range s.prop.Parts {
			got = append(got, strings.TrimSpace(fmt.Sprintf("%s:%s %s %v", p.Target, p.Dest, p.Kind, p.On)))
		}
		if s.prop.Problem != "" {
			got = append(got, s.prop.Problem)
		}
		if g := strings.Join(got, "|"); g != c.want {
			t.Errorf("%s: got %q want %q", c.name, g, c.want)
		}
		s.Drop()
	}
}

func TestInstallUpdateAndNested(t *testing.T) {
	w := newWorld(t)
	inner := makeZip(t, filepath.Join(w.dir, "i.zip"), map[string]string{"X/entry.lua": `self_ID = "X"`, "X/one": "1"})
	b, _ := os.ReadFile(inner)
	s, err := w.Stage(makeZip(t, filepath.Join(w.dir, "dl", "Xray_v1.0.zip"), map[string]string{"real.zip": string(b)}), "")
	w.ok(err)
	if len(s.prop.Parts) != 1 || s.prop.Version != "1.0" || s.prop.Name != "Xray" {
		t.Fatalf("%+v", s.prop)
	}
	n, err := w.Commit(s, "X", s.prop.Parts, Meta{Version: "1.0"}, "")
	w.ok(err)
	s.Drop()
	w.ok(w.Enable(n))
	s, err = w.Stage(makeZip(t, filepath.Join(w.dir, "dl", "X_v2.0.zip"), map[string]string{"X/entry.lua": `self_ID = "X"`, "X/two": "2"}), "")
	w.ok(err)
	if _, err := w.Commit(s, "X", s.prop.Parts, Meta{}, ""); err == nil {
		t.Fatal("overwrote without asking")
	}
	t.Setenv("HOME", filepath.Join(w.dir, "home"))
	_, err = w.Commit(s, "", s.prop.Parts, Meta{Version: "2.0"}, "X")
	w.ok(err)
	s.Drop()
	w.CleanTemp()
	g := tree(w.c.SavedDir)
	if strings.Contains(g, "one") || !strings.Contains(g, "two=2") {
		t.Fatal(g)
	}
	list, _ := os.ReadDir(w.c.LibSaved)
	if len(list) != 1 {
		t.Fatal(tree(w.c.LibSaved))
	}
	l, _ := w.Library()
	if l[0].Meta.Version != "2.0" || !l[0].On {
		t.Fatal(l[0])
	}
}

func TestEvilArchives(t *testing.T) {
	w := newWorld(t)
	for _, n := range []string{"../../evil", "/abs", `..\..\evil`, "C:/x", "a/../../b"} {
		_, err := w.Stage(makeZip(t, filepath.Join(w.dir, "dl", "e.zip"), map[string]string{n: "x"}), "")
		w.code(err, "bad-archive")
	}
	s, err := w.Stage(makeZip(t, filepath.Join(w.dir, "dl", "ok.zip"), map[string]string{"Mods/tech/a/entry.lua": ""}), "")
	w.ok(err)
	s.prop.Parts[0].Dest = "../out"
	_, err = w.Commit(s, "x", s.prop.Parts, Meta{}, "")
	w.code(err, "bad-path")
	os.WriteFile(filepath.Join(w.dir, "bad.zip"), []byte("not a zip"), 0o644)
	_, err = w.Stage(filepath.Join(w.dir, "bad.zip"), "")
	w.code(err, "broken-archive")
	s.Drop()
	if list, _ := os.ReadDir(w.c.LibSaved); len(list) != 0 {
		t.Fatal(list)
	}
}

func TestGitHub(t *testing.T) {
	w := newWorld(t)
	body := strings.Repeat("z", 5000)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/o/r/releases" {
			fmt.Fprintf(rw, `[{"tag_name":"v3-rc","prerelease":true,"assets":[{"name":"a.zip","browser_download_url":"x"}]},{"tag_name":"v2.1","assets":[{"name":"m.exe"},{"name":"m.7z","size":5000,"browser_download_url":"%s/f"}]}]`, srv.URL)
			return
		}
		rw.Write([]byte(body))
	}))
	defer srv.Close()
	GitHubAPI = srv.URL
	gitHubHosts["127.0.0.1"] = true
	r, err := LatestRelease("https://github.com/o/r/releases/latest", false, "2.1")
	w.ok(err)
	if r.Version != "2.1" || len(r.Assets) != 1 {
		t.Fatal(r)
	}
	p, err := w.Download(context.Background(), r.Assets[0])
	w.ok(err)
	if b, _ := os.ReadFile(p); string(b) != body {
		t.Fatal("bytes")
	}
	_, err = w.Download(context.Background(), Asset{Name: "x.zip", URL: "https://evil.example/x"})
	w.code(err, "not-direct")
	_, err = LatestRelease("https://github.com/o/r/tree/main/x", false, "")
	w.code(err, "not-direct")
}

func TestWhichRelease(t *testing.T) {
	rel := func(tag string, pre bool, files ...string) string {
		var a []string
		for _, f := range files {
			a = append(a, fmt.Sprintf(`{"name":%q}`, f))
		}
		return fmt.Sprintf(`{"tag_name":%q,"prerelease":%v,"assets":[%s]}`, tag, pre, strings.Join(a, ","))
	}
	body := ""
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { rw.Write([]byte(body)) }))
	defer srv.Close()
	defer func(s string) { GitHubAPI = s }(GitHubAPI)
	GitHubAPI = srv.URL
	for _, c := range []struct{ want, list, got string }{
		{"2.4", rel("v2.4", false) + "," + rel("v1.0.0", false, "old.7z"), ""},
		{"", rel("v2.4", false) + "," + rel("v1.0.0", false, "old.7z"), ""},
		{"3.4.3", rel("V_3.4.3", false, "X_3.4.3_changes.zip", "y_fix.zip") + "," + rel("V_3.4.0", false, "X.zip.001", "X.zip.002"), ""},
		{"3", rel("3", false, "X.part1.rar", "X.part2.rar"), ""},
		{"1.5.0", rel("v1.5.0.3407", true, "D.zip") + "," + rel("v1.4.4", false, "D.zip"), "1.5.0.3407"},
		{"1.4.4", rel("v1.5.0.3407", true, "D.zip") + "," + rel("v1.4.4", false, "D.zip"), "1.4.4"},
		{"1.9.9", rel("public-v0.4.36", false, "S.zip"), "public-v0.4.36"},
		{"0.5.1", rel("v0.5.1", true, "O.zip", "O.pdf"), "0.5.1"},
		{"1.0.4", rel("v1.0.4", false, "M_v1.0.4.ozp"), "1.0.4"},
	} {
		body = "[" + c.list + "]"
		r, err := LatestRelease("https://github.com/o/r/releases", false, c.want)
		got := ""
		if err == nil {
			got = r.Version
		}
		if got != c.got {
			t.Errorf("%s: got %q, want %q (%v)", c.list, got, c.got, err)
		}
	}
}

func TestDosNames(t *testing.T) {
	dir := t.TempDir()
	f, _ := os.Create(filepath.Join(dir, "a.zip"))
	z := zip.NewWriter(f)
	z.CreateHeader(&zip.FileHeader{Name: "\xa4and\xa3.lua", NonUTF8: true})
	z.CreateHeader(&zip.FileHeader{Name: "café.lua", NonUTF8: true})
	z.Close()
	f.Close()
	if err := Unpack(filepath.Join(dir, "a.zip"), filepath.Join(dir, "o"), nil); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"ñandú.lua", "café.lua"} {
		if _, err := os.Stat(filepath.Join(dir, "o", n)); err != nil {
			t.Error(err)
		}
	}
}

func TestVersions(t *testing.T) {
	d := func(s string) time.Time { x, _ := time.Parse("2006-01-02", s); return x }
	for _, c := range []struct {
		have, cat, rel string
		at             time.Time
		want           string
	}{
		{"2.2", "2.3", "", time.Time{}, "new"}, {"v2.3.0", "2.3", "", time.Time{}, "ok"}, {"2.10", "2.9", "", time.Time{}, "ok"},
		{"", "2.3", "2026-05-01", d("2026-06-01"), ""}, {"", "2.3", "2026-05-01", d("2026-04-01"), "new"}, {"", "2.3", "2026-05-01", time.Time{}, ""},
	} {
		if g := UpdateState(Meta{Version: c.have, Installed: c.at}, &Entry{Version: c.cat, Released: c.rel}); g != c.want {
			t.Errorf("%+v got %q", c, g)
		}
	}
}

func TestOvGMEConfig(t *testing.T) {
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "game"), 0o755)
	os.MkdirAll(filepath.Join(d, "mods"), 0o755)
	var r ovgmeRaw
	copy(r.Title[:], utf16.Encode([]rune("DCS Saved")))
	copy(r.Root[:], utf16.Encode([]rune(filepath.Join(d, "game"))))
	copy(r.Mods[:], utf16.Encode([]rune(filepath.Join(d, "mods"))))
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, r)
	if b.Len() != 2732 {
		t.Fatal(b.Len())
	}
	os.MkdirAll(filepath.Join(d, "ov", "DCS Saved"), 0o755)
	os.WriteFile(filepath.Join(d, "ov", "DCS Saved", "game.dat"), b.Bytes(), 0o644)
	os.WriteFile(filepath.Join(d, "ov", "DCS Saved", "Some mod.bck"), nil, 0o644)
	c := ReadOvGME(filepath.Join(d, "ov"))
	if len(c) != 1 || c[0].Title != "DCS Saved" || len(c[0].On) != 1 || c[0].On[0] != "Some mod" {
		t.Fatalf("%+v", c)
	}
}

func TestCatalog(t *testing.T) {
	b, err := os.ReadFile("../catalog.json")
	if err != nil {
		t.Skip()
	}
	c, err := ParseCatalog(b)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"A-4E-C v2.3": "a4e-c", "F-22A Raptor": "f-22a", "Some thing": "", "community-a4e-c-v2.3.0": "a4e-c"} {
		if g := c.Match(name, nil); g != want {
			t.Errorf("%s: %q", name, g)
		}
	}
	if g := c.Match("zzz", []string{"HighDigitSAMs"}); g != "highdigitsams" {
		t.Error(g)
	}
	n := 0
	for _, m := range c.Mods {
		if m.Direct {
			n++
		}
		if g := c.Match(m.Name, nil); g != m.ID {
			t.Errorf("%s does not find itself: %q", m.Name, g)
		}
	}
	t.Log("direct", n)
	for id := range ownInstaller {
		if m := c.Get(id); m == nil || m.Direct || !m.Installer {
			t.Errorf("%s: %+v", id, m)
		}
	}
}

func TestArrived(t *testing.T) {
	c := &Catalog{Mods: []Entry{
		{ID: "su", Name: "Su-35S Codename Flanker", DcsIds: []string{"Flanker5 by Codename Flanker"}},
		{ID: "packs", Name: "Military Assets for DCS", DcsIds: []string{"Military Asset Pack * by Currenthill"}},
		{ID: "loose", Name: "Some Sounds"}, {ID: "civ", Name: "Civil", DcsIds: []string{"Civilian Assets Pack*"}},
	}}
	for _, x := range []struct {
		awaited, name, ids, installed, id, maybe string
	}{
		{"su", "CH Military Asset Pack Germany 1.5.0", "Military Asset Pack Germany by Currenthill", "", "packs", ""},
		{"su", "Whatever", "Other by X", "", "", ""},
		{"su loose", "Su-35 new", "Flanker5 by Codename Flanker", "", "su", ""},
		{"loose su", "Su-35 new", "Flanker6", "flanker6", "su", ""},
		{"su loose", "update_file", "", "", "", "su loose"},
		{"su loose", "pack", "X", "", "", "loose"},
		{"", "pack", "X", "", "", ""},
	} {
		var ids []string
		if x.ids != "" {
			ids = []string{x.ids}
		}
		id, maybe := c.Arrived(strings.Fields(x.awaited), x.name, ids, map[string][]string{"su": {x.installed}})
		if id != x.id || strings.Join(maybe, " ") != x.maybe {
			t.Errorf("%+v: %q %v", x, id, maybe)
		}
	}
	if !c.Mods[1].Family() || c.Mods[0].Family() || c.Mods[3].Family() {
		t.Error("family")
	}
}

package core

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func (w *world) mods() {
	put(w.t, w.c.MainDir, "a.lua", "dcs a", old)
	put(w.t, w.c.LibMain, "Mapa/a.lua", "mod a", old)
	put(w.t, w.c.LibMain, "Otro/a.lua", "otro a", old)
	put(w.t, w.c.LibSaved, "Avion/Mods/aircraft/X/entry.lua", `self_ID = "X"`, old)
}
func (w *world) on() string { return strings.Join(w.onNames(), " ") }

func TestOnline(t *testing.T) {
	w := newWorld(t)
	w.mods()
	for _, m := range []string{"Mapa", "Avion", "Otro"} {
		w.ok(w.Enable(m))
	}
	before := tree(w.c.MainDir)
	w.ok(w.OnlineOn([]string{"Mapa", "Otro"}))
	w.is(w.on(), "Avion")
	if b, _ := os.ReadFile(filepath.Join(w.c.MainDir, "a.lua")); string(b) != "dcs a" {
		t.Fatal(string(b))
	}
	// One switched on since then joins the list, once.
	w.ok(w.Enable("Mapa"))
	w.ok(w.OnlineOn([]string{"Mapa", "Otro"}))
	w.is(strings.Join(w.st.Online, " "), "Mapa Otro")
	// Reopened, it still knows.
	e, err := Open(w.dir + "/app")
	w.ok(err)
	e.Running = w.Running
	w.Engine = e
	miss, err := w.OnlineOff()
	w.ok(err)
	w.is(strings.Join(miss, ""), "")
	w.is(w.on(), "Avion Mapa Otro")
	w.is(tree(w.c.MainDir), before)

	// A mod gone from the library is reported, and the rest go back.
	w.ok(w.OnlineOn([]string{"Mapa", "Otro"}))
	os.RemoveAll(filepath.Join(w.c.LibMain, "Mapa"))
	miss, err = w.OnlineOff()
	w.ok(err)
	w.is(strings.Join(miss, ""), "Mapa")
	w.is(w.on(), "Avion Otro")

	// Cut short half way, going back leaves all on.
	w.fault = func(s string) error {
		if s == "before-remove" {
			return os.ErrPermission
		}
		return nil
	}
	if w.OnlineOn([]string{"Otro"}) == nil {
		t.Fatal("no error")
	}
	w.fault = nil
	_, err = w.OnlineOff()
	w.ok(err)

	w.ok(w.PauseMain())
	w.code(w.OnlineOn([]string{"Avion"}), "paused-first")
	w.ok(w.ResumeMain())
	w.ok(w.SaveProfile("p"))
	w.ok(w.OnlineOn([]string{"Otro"}))
	_, err = w.ApplyProfile("p")
	w.ok(err)
	w.is(strings.Join(w.st.Online, " "), "")
	w.is(w.on(), "Avion Otro")
}

func TestGroups(t *testing.T) {
	w := newWorld(t)
	w.mods()
	w.ok(w.SaveGroup("", " Bad Men ", []string{"Mapa", "Avion", "Falta"}))
	w.code(w.SaveGroup("", "bad men", nil), "group-taken")
	w.ok(w.Enable("Otro"))
	left, err := w.SetGroup("Bad Men", true)
	w.ok(err)
	w.is(strings.Join(left, " "), "Falta")
	w.is(w.on(), "Otro Mapa Avion")
	_, err = w.SetGroup("Bad Men", false)
	w.ok(err)
	w.is(w.on(), "Otro")
	// What another manager has put is left alone.
	put(t, w.c.SavedDir, "Mods/aircraft/X/entry.lua", `self_ID = "X"`, old)
	left, err = w.SetGroup("Bad Men", true)
	w.ok(err)
	w.is(strings.Join(left, " "), "Avion Falta")
	w.ok(w.Disable("Mapa"))
	w.ok(w.SaveGroup("Bad Men", "BM", []string{"Mapa"}))
	w.ok(w.Delete("Mapa"))
	if _, g := w.Sets(); len(g) != 1 || g[0].Name != "BM" || len(g[0].Mods) != 0 {
		t.Fatalf("%+v", g)
	}
	w.ok(w.DeleteGroup("bm"))
	_, err = w.SetGroup("BM", true)
	w.code(err, "no-group")
}

func ovConfig(t *testing.T, dir, title, root, mods string) {
	var r ovgmeRaw
	copy(r.Title[:], utf16.Encode([]rune(title)))
	copy(r.Root[:], utf16.Encode([]rune(root)))
	copy(r.Mods[:], utf16.Encode([]rune(mods)))
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, r)
	put(t, dir, title+"/game.dat", b.String(), old)
}

func TestBringOvGME(t *testing.T) {
	w := newWorld(t)
	t.Setenv("HOME", w.dir)
	t.Setenv("ProgramData", w.dir)
	ov, dir := filepath.Join(w.dir, "OvGME"), filepath.Join(w.dir, "ovmods")
	put(t, dir, "Uno/Mods/tech/U/entry.lua", "uno", old)
	put(t, dir, "Uno/readme.txt", "lee", old)
	put(t, dir, "Dos.zip", "zip", old)
	put(t, dir, "Tres/x", "tres", old)
	put(t, dir, "suelto.txt", "no", old)
	ovConfig(t, ov, "SG", w.c.SavedDir, dir)
	ovConfig(t, ov, "Otro juego", w.dir, dir)
	put(t, ov, "SG/Dos.bck", "", old)
	put(t, w.c.LibSaved, "Tres/x", "mío", old)
	before := tree(dir)
	n := 0
	for _, s := range w.OvGME() {
		if s.Title == "Otro juego" && s.Target != "" {
			t.Fatal("not ours")
		}
		if s.Title != "SG" {
			continue
		}
		for _, m := range s.Mods {
			n++
			if m.On != (m.Name == "Dos.zip") || m.Here != (m.Name == "Tres") || m.Size == 0 {
				t.Fatalf("%+v", m)
			}
		}
	}
	if n != 3 {
		t.Fatal(n)
	}
	got, err := w.BringOvGME(dir, []string{"Uno", "Dos.zip", "Tres"})
	w.ok(err)
	w.is(strings.Join(got, " "), "Dos.zip Uno")
	w.is(tree(filepath.Join(w.c.LibSaved, "Uno")), tree(filepath.Join(dir, "Uno")))
	w.is(tree(dir), before)
	// Sharing the files with OvGME, taking ours away leaves theirs.
	w.ok(w.Enable("Uno"))
	w.ok(w.Disable("Uno"))
	w.ok(w.Delete("Uno"))
	w.is(tree(dir), before)
}

func TestSpace(t *testing.T) {
	w := newWorld(t)
	t.Setenv("HOME", w.dir)
	w.mods()
	w.ok(w.Enable("Mapa"))
	inst := filepath.Join(filepath.Dir(w.c.LibSaved), "Instaladores")
	for _, d := range []string{"PoBIT 1", "PoBIT 2", "Raro 1", "Suelto"} {
		put(t, inst, d+"/i.exe", "12345", old)
	}
	w.st.Setups = []*Setup{
		{Name: "PoBIT", Dir: filepath.Join(inst, "PoBIT 2"), Seen: true, Switch: true},
		{Name: "Raro", Dir: filepath.Join(inst, "Raro 2"), Seen: true, Files: []SetupFile{{Target: Main}}},
	}
	w.st.Meta["mapa"] = &Meta{File: "mapa.zip"}
	put(t, w.c.LibMain, "mapa.zip", "1234567", old)
	put(t, w.c.LibMain, "sin abrir.zip", "1", old)
	put(t, w.c.BackupDir, "changed-by-you/x/a", "123", old)
	put(t, w.c.BackupDir, "main/b.lua.old-20260101-101010", "1234", old)
	put(t, w.c.BackupDir, "_originales/PoBIT/k", "k", old)
	put(t, w.c.BackupDir, "_originales/Nadie/k", "kk", old)
	s := w.Space()
	var got, ids []string
	for _, j := range s.Junk {
		x := j.ID
		if !j.Safe {
			x = "!" + x
		}
		got, ids = append(got, x), append(ids, j.ID)
	}
	w.is(strings.Join(got, "\n"), "zip|mapa.zip\ninstaller|PoBIT 1\n!installer-used|Raro 1\n!installer-used|Suelto\nold|\nedits|\nleft|Nadie")
	if s.Setups != 5 || s.Active != 5 || s.Kept != int64(len("dcs a")+1) {
		t.Fatalf("%+v", s)
	}
	w.ok(w.Clean(ids))
	if s = w.Space(); len(s.Junk) != 2 || s.Kept != 6 {
		t.Fatalf("%+v", s)
	}
	w.ok(w.Disable("Mapa"))
	if b, _ := os.ReadFile(filepath.Join(w.c.MainDir, "a.lua")); string(b) != "dcs a" {
		t.Fatal(string(b))
	}
}

// A file of DCS that the mod changes without changing its size is not the mod already there.
func TestSameSizeIsNotTheSame(t *testing.T) {
	w := newWorld(t)
	put(t, w.c.MainDir, "a.lua", "original", old)
	put(t, w.c.LibMain, "Mod/a.lua", "cambiada", old)
	big := strings.Repeat("x", 300<<10)
	put(t, w.c.MainDir, "b.bin", big+"1", old)
	put(t, w.c.LibMain, "Grande/b.bin", big+"2", old)
	is := func(want bool) {
		t.Helper()
		l, err := w.Library()
		w.ok(err)
		for _, m := range l {
			if m.Elsewhere != want {
				t.Fatalf("%s %v", m.Name, m.Elsewhere)
			}
		}
	}
	is(false)
	put(t, w.c.MainDir, "a.lua", "cambiada", old.Add(time.Hour))
	put(t, w.c.MainDir, "b.bin", big+"2", old.Add(time.Hour))
	is(true)
	put(t, w.c.MainDir, "a.lua", "original", old)
	put(t, w.c.MainDir, "b.bin", big+"1", old)
	is(false)
	w.ok(w.SaveGroup("", "G", []string{"Mod", "Grande"}))
	left, err := w.SetGroup("G", true)
	w.ok(err)
	w.is(strings.Join(left, " "), "")
	w.is(w.on(), "Mod Grande")
}

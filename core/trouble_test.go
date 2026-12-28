package core

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math/rand"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

const logHead = "=== Log opened UTC 2026-11-06 21:03:52\n2026-11-06 21:03:52.100 INFO    APP (Main): DCS/2.9.34.31370 (x86_64; MT; Windows NT 10.0.26200)\n"

func logLine(level, msg string) string {
	return "2026-11-06 21:03:59.654 " + level + " Scripting (Main): " + msg + "\n"
}

func (w *world) log(body string) *Report {
	w.t.Helper()
	put(w.t, w.c.SavedDir, "Logs/dcs.log", strings.ReplaceAll(logHead+body, "\n", "\r\n"), time.Now())
	r, err := w.Diagnose("")
	w.ok(err)
	return r
}

func say(r *Report) string {
	s := r.Cause + ":" + r.Module
	for _, x := range r.Suspects {
		s += fmt.Sprintf(" %s/%d", x.Name, x.Level)
		for _, k := range x.Reasons {
			s += fmt.Sprintf(",%s*%d", k.Kind, k.Count)
		}
	}
	return s
}

func plane(w *world, mod, dir string) {
	put(w.t, w.c.LibSaved, mod+"/Mods/aircraft/"+dir+"/entry.lua", "self_ID = \""+dir+" by X\"\ndeclare_plugin(self_ID, {})", old)
	put(w.t, w.c.LibSaved, mod+"/Mods/aircraft/"+dir+"/bin/"+dir+".dll", dir, old)
}

func TestDiagnose(t *testing.T) {
	w := newWorld(t)
	if r, err := w.Diagnose(""); err != nil || !r.Empty {
		t.Fatal(r, err)
	}
	plane(w, "Helo pack", "uh60l")
	plane(w, "Jet", "Jet")
	plane(w, "Off one", "Off")
	put(t, w.c.SavedDir, "Mods/tech/ASSETS/entry.lua", `self_ID = "MY ASSETS"`, old)
	put(t, w.c.SavedDir, "Scripts/Hooks/someHook.lua", "x", old)
	w.ok(w.Enable("Helo pack"))
	w.ok(w.Enable("Jet"))
	sg := `C:\Users\someone\Saved Games\DCS\`

	r := w.log(logLine("ERROR  ", "plugin: MY ASSETS unit replace Strafe_Pit not allowed") +
		logLine("ERROR  ", `[string "`+sg+`Scripts\Hooks\someHook.lua"]:158: attempt to index a nil value`) +
		"stack traceback:\n\t[C]: ?\n" +
		logLine("ERROR  ", `Failed to load `+sg+`Mods\aircraft\Jet\bin\Jet.dll: (126) The specified module could not be found.`) +
		logLine("ERROR  ", `texture '`+w.c.SavedDir+`/Mods/aircraft/uh60l/Textures/a.dds' not found`) +
		logLine("ERROR  ", "negative weight of payload x") + logLine("INFO   ", sg+`Mods\aircraft\Jet\x`) +
		"=== Log closed.\n")
	w.is(say(r), ": someHook.lua/2,lua*1 Jet/2,dll*1 ASSETS/1,dup*1 Helo pack/1,files*1")
	if !r.Ended || r.DCS != "2.9.34.31370" || r.Noise != 1 || r.Start.Format("15:04") != "21:03" || r.Suspects[1].Mod != "Jet" || !r.Suspects[1].On {
		t.Fatalf("%+v", r)
	}

	crash := func(code string, frames ...string) string {
		s := "2026-11-06 21:42:19.100 INFO    EDCORE (Main): try to write dump information\n"
		at := "2026-11-06 21:42:19.101 INFO    EDCORE (Main): "
		s += at + "# -------------- 20261106-224219 --------------\n" + at + "# " + code + " at 00007ff8abcd1234 00:00000000\n" + at + "SymInit: Symbol-SearchPath: 'x'\n"
		for _, f := range frames {
			s += at + "0x000000000012ab34 (" + f + "): func + 0x12\n"
		}
		s += at + "enumerating loaded modules\n"
		for _, m := range []string{`C:\DCS World\bin\DCS.exe`, `C:\DCS World\bin\edCore.dll`, sg + `Mods\aircraft\uh60l\bin\UH60L.dll`, w.c.MainDir + `\Mods\aircraft\F14\bin\HeatblurJESTER.dll`, `C:\Windows\System32\amdxx64.dll`} {
			s += at + m + ", 1234 bytes\n"
		}
		return s + "=== Log closed.\n"
	}
	av := "C0000005 ACCESS_VIOLATION"
	w.is(say(w.log(crash(av, "edCore", "UH60L", "DCS"))), "mod:UH60L Helo pack/3,crash*1")
	w.is(say(w.log(crash(av, "HeatblurJESTER", "DCS"))), "module:f14")
	w.is(say(w.log(crash(av, "amdxx64", "dx11backend"))), "driver:amdxx64")
	w.is(say(w.log(crash(av, "edCore", "DCS"))), "unknown:")
	mem := strings.Replace(crash("80000003 BREAKPOINT", "edCore", "UH60L"), "func +", "ed::fatal_out_of_memory +", 1)
	w.is(say(w.log(mem)), "memory:")

	r = w.log(logLine("INFO   ", "plugin: SKIPPED 'Jet by X': disabled by 'Other'"))
	w.is(say(r), ": Jet/2,skipped*1")
	if r.Ended || r.Suspects[0].Reasons[0].Arg != "disabled by 'Other'" {
		t.Fatalf("%+v", r)
	}

	// The zips of the crashes; one cut short is passed over.
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, _ := z.Create("dcs.log-20261106-224219.log")
	f.Write([]byte(logHead + crash(av, "UH60L")))
	z.Close()
	put(t, w.c.SavedDir, "Logs/dcs.log-20261106-224219.zip", b.String(), old)
	put(t, w.c.SavedDir, "Logs/dcs.log-20261107-224219.zip", b.String()[:200], old)
	s := w.Sessions()
	if len(s) != 2 || !s[1].Crashed {
		t.Fatal(s)
	}
	r, err := w.Diagnose(s[1].ID)
	w.ok(err)
	w.is(say(r), "mod:UH60L Helo pack/3,crash*1")
	if _, err := w.Diagnose(`..\Config\options.lua`); err == nil {
		t.Fatal("read something else")
	}

	put(t, w.c.LibSaved, "Deep/Mods/aircraft/Outer/Inner/entry.lua", "x", old)
	w.ok(w.Enable("Deep"))
	w.is(say(w.log("")), ": Deep/2,nested*1")
}

func huntWorld(t *testing.T, r *rand.Rand) (w *world, all []string) {
	w = newWorld(t)
	for i := 0; i < 1+r.Intn(5); i++ {
		n := fmt.Sprint("M", i)
		plane(w, n, n)
		if r.Intn(2) == 0 {
			put(t, w.c.LibSaved, n+"/Mods/shared.lua", n, old)
		}
		if r.Intn(3) == 0 {
			put(t, w.c.LibMain, n+"/bin/DCS.exe", n, old)
		}
		w.ok(w.Enable(n))
		all = append(all, n)
	}
	for i := 0; i < r.Intn(4); i++ {
		n := fmt.Sprint("Mods/tech/H", i)
		put(t, w.c.SavedDir, n+"/entry.lua", fmt.Sprintf("self_ID = \"H%d\"", i), old)
		put(t, w.c.SavedDir, n+"/a/b.txt", n, old)
		all = append(all, "@"+n)
	}
	return
}

func (w *world) dcs() string {
	return tree(w.c.SavedDir) + "\n--\n" + tree(w.c.MainDir)
}

func (w *world) isIn(what string) bool {
	if strings.HasPrefix(what, "@") {
		return exists(osPath(w.c.SavedDir, what[1:]+"/entry.lua"))
	}
	return w.layerAny(what)
}

func TestHuntRandom(t *testing.T) {
	for seed := int64(0); seed < 60; seed++ {
		r := rand.New(rand.NewSource(seed))
		w, all := huntWorld(t, r)
		before := w.dcs()
		kind := r.Intn(5) // 0-2 one culprit, 3 two together, 4 something else
		bad := map[string]bool{all[r.Intn(len(all))]: true}
		if kind == 3 {
			bad[all[r.Intn(len(all))]] = true
		}
		w.ok(w.HuntStart())
		if err := w.Enable("M0"); err == nil || err.Error() != "hunting" {
			t.Fatal(err)
		}
		for i := 0; w.st.Hunt.Phase != "done"; i++ {
			if i > 12 {
				t.Fatal("never ends")
			}
			if v := w.Hunt(); !v.Ready || v.Left < 1 {
				t.Fatalf("%d: %+v", seed, v)
			}
			if r.Intn(4) == 0 { // the program closed half way
				if len(w.st.Hunt.Testing) > 0 {
					w.ok(w.huntPartial())
					if w.Hunt().Ready {
						t.Fatal("ready")
					}
				}
				e, err := Open(filepath.Join(w.dir, "app"))
				w.ok(err)
				e.Running = func() string { return "" }
				w.Engine = e
				_, err = e.Recover()
				w.ok(err)
				w.ok(w.HuntRetry())
			}
			fails := true
			for b := range bad {
				fails = fails && w.isIn(b)
			}
			w.ok(w.HuntAnswer(fails || kind == 4))
		}
		h := *w.st.Hunt
		want := "found"
		if kind == 4 {
			want = "others"
		} else if len(bad) == 2 {
			want = "together"
		}
		if h.Result != want || (want == "found" && !bad[h.Suspects[0]]) {
			t.Fatalf("%d: %+v %v", seed, h, bad)
		}
		w.ok(w.HuntEnd(false))
		if got := settled(w.c.SavedDir, strings.Split(before, "\n--\n")[0]) + "\n--\n" + tree(w.c.MainDir); got != before {
			t.Fatalf("%d:\n%s\nwas\n%s", seed, got, before)
		}
		if w.st.Hunt != nil || exists(w.asideDir()) {
			t.Fatal("left something")
		}
	}
}

func (e *Engine) huntPartial() error {
	h := e.st.Hunt
	x := h.Testing[0]
	if strings.HasPrefix(x, "@") {
		return e.setAside(x[1:], true)
	}
	return e.disable(x)
}

func TestHuntLeavesOut(t *testing.T) {
	w := newWorld(t)
	plane(w, "A", "A")
	put(t, w.c.SavedDir, "Mods/tech/Bad/entry.lua", "x", old)
	w.ok(w.Enable("A"))
	w.ok(w.HuntStart())
	for w.st.Hunt.Phase != "done" {
		w.ok(w.HuntAnswer(w.isIn("@Mods/tech/Bad")))
	}
	w.ok(w.HuntEnd(true))
	if !w.layerAny("A") || exists(osPath(w.c.SavedDir, "Mods/tech/Bad")) || !exists(osPath(w.c.LibSaved, "Bad/Mods/tech/Bad/entry.lua")) || exists(w.asideDir()) {
		t.Fatal(tree(w.dir))
	}
	w.ok(w.Enable("Bad"))
	if !w.isIn("@Mods/tech/Bad") {
		t.Fatal("not back")
	}
}

func TestProfilesWithSkins(t *testing.T) {
	w := newWorld(t)
	for _, n := range []string{"A", "B", "C"} {
		w.skin(w.c.LibSaved, "Pack/Liveries/F/"+n, n, "")
	}
	plane(w, "Jet", "Jet")
	w.skin(w.c.SavedDir, "Liveries/F/Mine1", "m1", "")
	w.skin(w.c.SavedDir, "Liveries/F/Mine2", "m2", "")
	use := func(n string) {
		t.Helper()
		_, err := w.ApplyProfile(n)
		w.ok(err)
		l, _ := w.Profiles()
		for _, p := range l {
			if p.InUse != (p.Name == n) {
				t.Fatalf("%s in use: %v, applying %s", p.Name, p.InUse, n)
			}
		}
	}
	w.ok(w.SetSkins([]string{"Pack|saved|Liveries/F/A"}, true))
	w.ok(w.Enable("Jet"))
	w.ok(w.SaveProfile("one"))
	one := w.onPaths()
	w.ok(w.SetSkins([]string{"Pack|saved|Liveries/F/A", "|saved|Liveries/F/Mine1"}, false))
	w.ok(w.SetSkins([]string{"Pack|saved|Liveries/F/B", "Pack|saved|Liveries/F/C"}, true))
	w.ok(w.Disable("Jet"))
	w.ok(w.SaveProfile("two"))
	two := w.onPaths()
	if one == two {
		t.Fatal(one)
	}
	w.ok(w.Disable("Pack"))
	w.ok(w.SaveProfile("none"))
	none := w.onPaths()
	for _, s := range []struct{ n, want string }{{"one", one}, {"two", two}, {"one", one}, {"none", none}, {"two", two}, {"none", none}, {"one", one}} {
		use(s.n)
		if got := w.onPaths(); got != s.want {
			t.Fatalf("%s: %v, not %v", s.n, got, s.want)
		}
		if got := w.layerAny("Jet"); got != (s.n == "one") {
			t.Fatal("jet", got)
		}
	}
	// One that came later is left alone; an old profile leaves all skins alone.
	w.skin(w.c.SavedDir, "Liveries/F/New", "new", "")
	use("two")
	if !strings.Contains(w.skinsOn(), "|saved|Liveries/F/New") {
		t.Fatal(w.skinsOn())
	}
	w.st.Profiles = []Profile{{Name: "old", Mods: []string{"Jet"}}}
	_, err := w.ApplyProfile("old")
	w.ok(err)
	if !strings.Contains(w.skinsOn(), "Mine2") || !w.layerAny("Jet") || w.layerAny("Pack") {
		t.Fatal(w.skinsOn())
	}
}

func (w *world) onPaths() string {
	var out []string
	for _, s := range w.list() {
		if s.On {
			out = append(out, s.Path)
		}
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func rawDDS(w, h int, c color.NRGBA) string {
	b := make([]byte, 128)
	copy(b, "DDS ")
	for i, v := range map[int]uint32{12: uint32(h), 16: uint32(w), 80: 0x41, 88: 32, 92: 0xff0000, 96: 0xff00, 100: 0xff} {
		binary.LittleEndian.PutUint32(b[i:], v)
	}
	for i := 0; i < w*h; i++ {
		b = append(b, c.B, c.G, c.R, 0)
	}
	return string(b)
}

func TestThumbs(t *testing.T) {
	w := newWorld(t)
	red, blue := rawDDS(64, 32, color.NRGBA{200, 10, 10, 0}), rawDDS(300, 300, color.NRGBA{10, 10, 200, 0})
	lua := func(tex string) string {
		return "livery = {\n{\"pilot\", 0, \"suit\", false};\n--{\"body\", 0, \"old_fuselage\", false};\n{\"x\", 1, \"fus_nrm\", false};\n{\"m\", DIFFUSE, \"" + tex + "\", false};\n}\nname = \"n\""
	}
	pack := "Pack/Mods/tech/P/Liveries/F/"
	put(t, w.c.LibSaved, "Pack/Mods/tech/P/entry.lua", "x", old)
	put(t, w.c.LibSaved, pack+"A/description.lua", lua("jet_fus"), old)
	put(t, w.c.LibSaved, pack+"A/Jet_Fus.dds", red, old)
	put(t, w.c.LibSaved, pack+"A/suit.dds", blue, old)
	put(t, w.c.LibSaved, pack+"B/description.lua", lua(`..\\a\\JET_fus`), old)
	put(t, w.c.LibSaved, pack+"C/description.lua", lua("common_body"), old)
	put(t, w.c.LibSaved, pack+"D/description.lua", lua("../../../../../../../../secret"), old)
	put(t, w.c.LibSaved, pack+"E/description.lua", "name='e'", old)
	put(t, w.c.LibSaved, pack+"E/broken.dds", red[:300], old)
	put(t, w.c.LibSaved, pack+"E/small.dds", red[:128]+red[128:200], old)
	put(t, w.dir, "secret.dds", red, old)
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, _ := z.Create("common_body.dds")
	f.Write([]byte(red))
	z.Close()
	put(t, w.c.LibSaved, "Pack/Mods/tech/P/Textures/x.zip", b.String(), old)
	b.Reset()
	z = zip.NewWriter(&b)
	f, _ = z.Create("Z/description.lua")
	f.Write([]byte(lua("jet_fus")))
	f, _ = z.Create("Z/jet_fus.dds")
	f.Write([]byte(red))
	z.Close()
	put(t, w.c.SavedDir, "Liveries/F/Z.zip", b.String(), old)
	for id, want := range map[string]bool{"Pack|saved|Mods/tech/P/Liveries/F/A": true, "Pack|saved|Mods/tech/P/Liveries/F/B": true, "Pack|saved|Mods/tech/P/Liveries/F/C": true, "Pack|saved|Mods/tech/P/Liveries/F/D": false, "Pack|saved|Mods/tech/P/Liveries/F/E": false, "|saved|Liveries/F/Z.zip": true, "nope|saved|x": false} {
		for range 2 { // the second time comes from disk
			u, err := w.SkinThumb(id)
			w.ok(err)
			if (u != "") != want {
				t.Fatalf("%s: %.60q", id, u)
			}
			if want {
				m := decodeURL(t, u)
				if r, _, bl, _ := m.At(3, 3).RGBA(); m.Bounds().Dx() != 64 || r>>8 < 180 || bl>>8 > 40 {
					t.Fatal(id, m.Bounds(), r>>8, bl>>8)
				}
			}
		}
	}
	p, err := w.SkinPictures("Pack|saved|Mods/tech/P/Liveries/F/A")
	w.ok(err)
	if len(p) != 2 || p[0].Name != "jet_fus" || p[1].Name != "suit" {
		t.Fatal(len(p))
	}
}

func decodeURL(t *testing.T, u string) image.Image {
	b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(u, "data:image/jpeg;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestLauncher(t *testing.T) {
	w := newWorld(t)
	exe, args, err := w.Launcher()
	w.ok(err)
	if exe != filepath.Join(w.c.MainDir, "bin", "DCS.exe") || args != "" {
		t.Fatal(exe, args)
	}
	w.Running = func() string { return "DCS.exe" }
	if _, _, err := w.Launcher(); err == nil {
		t.Fatal("open twice")
	}
}

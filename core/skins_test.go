package core

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func (w *world) skin(root, dir, name, body string) {
	put(w.t, root, dir+"/description.lua", "livery = {}\n-- name = \"no\"\nname = \""+name+"\"\ncountries = {\"SPN\", \"USA\"}\n"+body, old)
	put(w.t, root, dir+"/tex.dds", name, old)
}

func (w *world) list() map[string]*Skin {
	w.t.Helper()
	l, err := w.Skins()
	w.ok(err)
	m := map[string]*Skin{}
	for _, s := range l {
		if m[s.ID] != nil {
			w.t.Fatal("twice", s.ID)
		}
		m[s.ID] = s
	}
	return m
}

func (w *world) skinsOn() string {
	var out []string
	for id, s := range w.list() {
		if s.On {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func TestParseSkin(t *testing.T) {
	s := parseSkin([]byte("livery = {\r\n\t{\"F18\", 0 ,\"../Ala 12/tex\",false};\r\n{\"x\", 1, [[..\\..\\F-16C_50\\Red 2.0\\a]], false}}\r\n--name = \"old\"\r\nname = 'Ala 15'\r\nname_ru = \"x\"\r\ncountries = {\"SPN\",\r\n'USA'}\r\n"))
	if s.name != "Ala 15" || !reflect.DeepEqual(s.countries, []string{"SPN", "USA"}) || !reflect.DeepEqual(s.refs, []string{"|ala 12", "f-16c_50|red 2.0"}) {
		t.Fatalf("%+v", s)
	}
}

func TestSkinsOneByOne(t *testing.T) {
	w := newWorld(t)
	w.skin(w.c.LibSaved, "Pack/Liveries/F-14B/A", "a", "")
	w.skin(w.c.LibSaved, "Pack/Liveries/F-14B/B", "b", `x = {"t", 0, "../A/tex", false}`)
	w.skin(w.c.LibSaved, "Pack/Liveries/UH-1H/C", "c", `x = {"t", 0, "../common/tex", false}`)
	put(t, w.c.LibSaved, "Pack/Liveries/UH-1H/common/tex.dds", "common", old)
	w.skin(w.c.LibSaved, "Plane/Mods/aircraft/X/Liveries/X/D", "d", "")
	put(t, w.c.LibSaved, "Plane/Mods/aircraft/X/entry.lua", "self_ID = \"X\"", old)
	put(t, w.c.LibSaved, "Plane/Mods/aircraft/X/Shapes/x.edm", "x", old)
	before := tree(w.c.SavedDir)
	if l := w.list(); len(l) != 3 || l["Pack|saved|Liveries/F-14B/A"].Name != "a" || w.skinsOn() != "" {
		t.Fatal(l)
	}
	const A, B, C = "Pack|saved|Liveries/F-14B/A", "Pack|saved|Liveries/F-14B/B", "Pack|saved|Liveries/UH-1H/C"
	// One skin of a pack that is off; it brings the one it borrows from, and the shared textures.
	w.ok(w.SetSkins([]string{B}, true))
	w.is(w.skinsOn(), A+" "+B)
	if l := w.list(); len(l[A].UsedBy) != 1 || !strings.Contains(tree(w.c.SavedDir), "common/tex.dds=common") {
		t.Fatal(tree(w.c.SavedDir))
	}
	w.ok(w.SetSkins([]string{C}, true))
	w.ok(w.SetSkins([]string{A}, false))
	w.is(w.skinsOn(), B+" "+C)
	if len(w.st.Layers) != 1 {
		t.Fatal("layers", len(w.st.Layers))
	}
	// The choice outlives switching the whole pack, reopening and updating.
	w.ok(w.Disable("Pack"))
	w.is(settled(w.c.SavedDir, before), before)
	w.reopen()
	w.ok(w.Enable("Pack"))
	w.is(w.skinsOn(), B+" "+C)
	w.ok(w.SetSkins([]string{B, C}, false))
	w.is(settled(w.c.SavedDir, before), before)
	if m, _ := w.Library(); m[0].On || !m[0].Skins || m[1].Skins {
		t.Fatal(m)
	}
	// All off: switching the pack on means all.
	w.ok(w.Enable("Pack"))
	w.is(w.skinsOn(), A+" "+B+" "+C)
	w.ok(w.Disable("Pack"))
	// The skins of an aircraft mod show up when it is on.
	w.ok(w.Enable("Plane"))
	const D = "Plane|saved|Mods/aircraft/X/Liveries/X/D"
	w.is(w.skinsOn(), D)
	w.ok(w.SetSkins([]string{D}, false))
	if m, _ := w.Library(); !m[1].On || len(w.Check()) != 0 {
		t.Fatal(m)
	}
	w.ok(w.Disable("Plane"))
	w.is(settled(w.c.SavedDir, before), before)
}

func TestSkinsByHand(t *testing.T) {
	w := newWorld(t)
	w.skin(w.c.SavedDir, "Liveries/F-14B/Mine", "mine", "")
	w.skin(w.c.SavedDir, "Liveries/F-14B/Other", "other", "")
	makeZip(t, osPath(w.c.SavedDir, "Liveries/F-14B/z.zip"), map[string]string{"description.lua": `name = "zipped"`})
	before := tree(w.c.SavedDir)
	const mine, kept = "|saved|Liveries/F-14B/Mine", LoosePack + "|saved|Liveries/F-14B/Mine"
	if l := w.list(); len(l) != 3 || l["|saved|Liveries/F-14B/z.zip"].Name != "zipped" {
		t.Fatal(l)
	}
	w.ok(w.SetSkins([]string{mine, "|saved|Liveries/F-14B/z.zip"}, false))
	if s := tree(w.c.SavedDir); strings.Contains(s, "Mine") || strings.Contains(s, "z.zip") || !strings.Contains(s, "Other") {
		t.Fatal(s)
	}
	if l := w.list(); len(l) != 3 || l[kept] == nil || l[kept].On {
		t.Fatal(l)
	}
	w.ok(w.SetSkins([]string{kept}, true))
	if s := tree(w.c.SavedDir); !strings.Contains(s, "Mine/tex.dds=mine") || strings.Contains(s, "z.zip") {
		t.Fatal(s)
	}
	w.ok(w.SetSkins([]string{LoosePack + "|saved|Liveries/F-14B/z.zip"}, true))
	w.is(settled(w.c.SavedDir, before), before)
	// A pack another manager has put in DCS is one entry, not two.
	w.skin(w.c.LibSaved, "Ov/Liveries/F-14B/Other", "other", "")
	if l := w.list(); len(l) != 3 || !l["Ov|saved|Liveries/F-14B/Other"].Elsewhere {
		t.Fatal(l)
	}
	w.Running = func() string { return "DCS.exe" }
	w.code(w.SetSkins([]string{kept}, false), "dcs-open")
	if w.SkinFolder("|saved|../../x") != "" || w.SkinFolder("..|saved|Liveries/a/b") != "" || w.SkinFolder(kept) == "" {
		t.Fatal("folder")
	}
}

// Random switches of packs that overlap, with crashes: what is in DCS always comes from what is on, and all off leaves it as it was.
func TestSkinsRandom(t *testing.T) {
	for seed := int64(0); seed < 80; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			skinsRandom(t, seed)
		})
	}
}

func skinsRandom(t *testing.T, seed int64) {
	{
		r := rand.New(rand.NewSource(seed))
		w := newWorld(t)
		w.skin(w.c.SavedDir, "Liveries/U0/S0", "hand", "")
		before := tree(w.c.SavedDir)
		var ids []string
		body := map[string]string{}
		for p := 0; p < 3; p++ {
			n := fmt.Sprintf("P%d", p)
			for i := 0; i < 6; i++ {
				if r.Intn(3) == 0 {
					continue
				}
				dir := fmt.Sprintf("Liveries/U%d/S%d", i%2, i)
				w.skin(w.c.LibSaved, n+"/"+dir, n+dir, "")
				ids = append(ids, skinID(n, Saved, dir))
				body[ids[len(ids)-1]] = n + dir
			}
		}
		for step := 0; step < 40; step++ {
			crash := r.Intn(4) == 0
			if crash {
				left := r.Intn(8)
				w.fault = func(string) error {
					if left--; left < 0 {
						return errCrash
					}
					return nil
				}
			}
			var err error
			if r.Intn(4) == 0 {
				n := fmt.Sprintf("P%d", r.Intn(3))
				if len(w.partsOf(n)) == 0 {
					continue
				}
				if r.Intn(2) == 0 {
					err = w.Enable(n)
				} else {
					err = w.Disable(n)
				}
			} else {
				var some []string
				for _, id := range ids {
					if r.Intn(3) == 0 {
						some = append(some, id)
					}
				}
				want := r.Intn(2) == 0
				if err = w.SetSkins(some, want); err == nil {
					l := w.list()
					for _, id := range some {
						if l[id].On != want {
							t.Fatal(seed, step, id, want)
						}
					}
				}
			}
			if err != nil && !crash {
				t.Fatal(seed, step, err)
			}
			w.fault = nil
			if crash {
				w.reopen()
				_, err := w.Recover()
				w.ok(err)
			}
			// Every skin in DCS is the one of the highest pack that has it on.
			top := map[string]string{}
			for _, l := range w.st.Layers {
				for _, f := range l.Files {
					if d, _, _, ok := skinPath(f.Path); ok {
						top[d] = body[skinID(l.Mod, Saved, d)]
					}
				}
			}
			if top["Liveries/U0/S0"] == "" {
				top["Liveries/U0/S0"] = "hand"
			}
			found := 0
			filepath.WalkDir(filepath.Join(w.c.SavedDir, "Liveries"), func(p string, d os.DirEntry, err error) error {
				if err == nil && d.Name() == "tex.dds" {
					rel, _ := filepath.Rel(w.c.SavedDir, filepath.Dir(p))
					b, _ := os.ReadFile(p)
					if string(b) != top[filepath.ToSlash(rel)] {
						t.Fatal(seed, step, rel, string(b), top)
					}
					found++
				}
				return nil
			})
			if found != len(top) || len(w.Check()) != 0 {
				t.Fatal(seed, step, found, top, w.Check())
			}
		}
		w.ok(w.SetSkins(ids, false))
		w.is(settled(w.c.SavedDir, before), before)
		if len(w.st.Layers) != 0 || len(w.st.Originals[Saved]) != 0 {
			t.Fatal("left", seed)
		}
	}
}

// The way real packs are made: zipped skins that borrow from other zips, and folders whose textures are elsewhere in the pack.
func TestSkinsZippedPack(t *testing.T) {
	w := newWorld(t)
	const pack = "Mods/tech/LF/"
	put(t, w.c.SavedDir, pack+"entry.lua", "self_ID = \"LF\"", old)
	put(t, w.c.SavedDir, pack+"Textures/a.zip", "textures", old)
	os.MkdirAll(osPath(w.c.SavedDir, pack+"Liveries/AV8BNA"), 0o755)
	makeZip(t, osPath(w.c.SavedDir, pack+"Liveries/AV8BNA/Basic - Green.zip"), map[string]string{"description.lua": "name = \"Basic\"\ncountries = {}", "a.dds": "x"})
	makeZip(t, osPath(w.c.SavedDir, pack+"Liveries/AV8BNA/No.4 (1).zip"), map[string]string{"description.lua": "livery={{\"A\", 0 ,\"../Basic - Green/T2\",false};}\nname=\"Four\" -- x", "a.dds": "x"})
	put(t, w.c.SavedDir, pack+"Liveries/ch-47d/IRIAF/description.lua", "--name = \"no\"\nlivery = {}", old)
	before := tree(w.c.SavedDir)
	if l := w.LooseMods(); len(l) != 1 || l[0].Skins != 3 {
		t.Fatal(l)
	}
	n, err := w.Adopt("Mods/tech/LF")
	w.ok(err)
	id := func(p string) string { return skinID(n, Saved, pack+"Liveries/"+p) }
	basic, four, ch := id("AV8BNA/Basic - Green.zip"), id("AV8BNA/No.4 (1).zip"), id("ch-47d/IRIAF")
	if l := w.list(); len(l) != 3 || l[basic].Name != "Basic" || l[four].Name != "Four" || l[ch].Name != "IRIAF" || len(l[basic].UsedBy) != 1 || len(l[basic].Countries) != 0 {
		t.Fatalf("%+v", l)
	}
	w.ok(w.SetSkins([]string{basic, four, ch}, false))
	w.is(w.skinsOn(), "")
	w.ok(w.SetSkins([]string{four}, true))
	w.is(w.skinsOn(), basic+" "+four)
	if !strings.Contains(tree(w.c.SavedDir), "Textures/a.zip=textures") {
		t.Fatal("no textures")
	}
	w.ok(w.SetSkins([]string{ch}, true))
	w.is(settled(w.c.SavedDir, before), before)
}

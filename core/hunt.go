package core

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Hunt looks for the mod that breaks DCS by halves: the player tries DCS, says whether it still fails, and half of the
// suspects are cleared each time. Mods put by hand take part too: their folder is set aside, never copied nor deleted.
type Hunt struct {
	Mods     []string  `json:"mods"`     // the ones that were on, in order
	Loose    []string  `json:"loose"`    // the ones put by hand: Mods/aircraft/X
	Suspects []string  `json:"suspects"` // a loose one starts with «@»
	Testing  []string  `json:"testing"`  // what is in DCS for this try
	Phase    string    `json:"phase"`    // none, halves, alone, done
	Result   string    `json:"result"`   // found, together, others
	Tries    int       `json:"tries"`
	Since    time.Time `json:"since"`
}

// HuntView is the hunt as the window shows it.
type HuntView struct {
	Hunt
	Ready   bool `json:"ready"`   // DCS has exactly what this try needs
	Left    int  `json:"left"`    // tries still to go, at most
	Ran     bool `json:"ran"`     // DCS has been opened since
	Crashed bool `json:"crashed"` // and it crashed
}

// asideDir is beside Mods, on the same drive: setting a mod aside is a change of name, whatever its size.
func (e *Engine) asideDir() string {
	return filepath.Join(e.cfg.SavedDir, "Modhangar Manager - apartados")
}

func (e *Engine) hunting() error {
	if e.st.Hunt != nil {
		return fail("hunting")
	}
	// What changes in DCS while an installer is open is taken as its own.
	if s := e.openSetup(); s != nil {
		return fail("setup-open", s.Name)
	}
	return nil
}

func (e *Engine) Hunt() *HuntView {
	e.mu.Lock()
	defer e.mu.Unlock()
	h := e.st.Hunt
	if h == nil {
		return nil
	}
	v := &HuntView{Hunt: *h, Ready: e.huntReady()}
	for n := len(h.Suspects); n > 1; n = (n + 1) / 2 {
		v.Left++
	}
	if h.Phase != "done" {
		v.Left++
	}
	dir := filepath.Join(e.cfg.SavedDir, "Logs")
	if st := stat(filepath.Join(dir, "dcs.log")); st != nil && st.ModTime().After(h.Since) {
		v.Ran = true
	}
	list, _ := os.ReadDir(dir)
	for _, d := range list {
		if crashZipRe.MatchString(d.Name()) || strings.HasSuffix(strings.ToLower(d.Name()), ".crash") {
			if st, err := d.Info(); err == nil && st.ModTime().After(h.Since) {
				v.Ran, v.Crashed = true, true
			}
		}
	}
	return v
}

func (e *Engine) huntReady() bool {
	h := e.st.Hunt
	want := map[string]bool{}
	for _, t := range h.Testing {
		want[strings.ToLower(t)] = true
	}
	on := map[string]bool{}
	for _, l := range e.st.Layers {
		if l.Status != stActive {
			return false
		}
		on[nameKey(l.Mod)] = true
	}
	for _, m := range h.Mods {
		if len(e.partsOf(m)) > 0 && on[nameKey(m)] != want[strings.ToLower(m)] {
			return false
		}
	}
	for _, p := range h.Loose {
		if exists(osPath(e.asideDir(), p)) == want["@"+strings.ToLower(p)] {
			return false
		}
	}
	return true
}

// HuntStart takes every mod out of DCS, for the first try.
func (e *Engine) HuntStart() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkFree(); err != nil {
		return err
	}
	if err := e.hunting(); err != nil {
		return err
	}
	for _, m := range e.onNames() {
		if e.stuck(m) {
			return fail("setup-part", m)
		}
	}
	h := &Hunt{Mods: e.onNames(), Loose: []string{}, Testing: []string{}, Phase: "none", Since: time.Now()}
	h.Suspects = append([]string{}, h.Mods...)
	for _, l := range e.loose() {
		h.Loose = append(h.Loose, l.Path)
		h.Suspects = append(h.Suspects, "@"+l.Path)
	}
	if len(h.Suspects) == 0 {
		return fail("hunt-none")
	}
	e.st.Hunt = h
	if err := e.save(); err != nil {
		e.st.Hunt = nil
		return err
	}
	return e.huntSet()
}

// huntSet leaves in DCS only what this try needs. It can be repeated if it was cut short.
func (e *Engine) huntSet() error {
	h := e.st.Hunt
	want := map[string]bool{}
	for _, t := range h.Testing {
		want[strings.ToLower(t)] = true
	}
	on := e.onNames()
	for i := len(on) - 1; i >= 0; i-- {
		if !want[strings.ToLower(on[i])] {
			if err := e.disable(on[i]); err != nil {
				return err
			}
		}
	}
	for _, p := range h.Loose {
		if err := e.setAside(p, !want["@"+strings.ToLower(p)]); err != nil {
			return err
		}
	}
	for _, m := range h.Mods {
		if want[strings.ToLower(m)] && len(e.partsOf(m)) > 0 {
			if err := e.enable(m); err != nil {
				return err
			}
		}
	}
	h.Since = time.Now()
	return e.save()
}

func (e *Engine) setAside(rel string, out bool) error {
	in, aside := osPath(e.cfg.SavedDir, rel), osPath(e.asideDir(), rel)
	from, to := aside, in
	if out {
		from, to = in, aside
	}
	if !exists(from) {
		return nil
	}
	if exists(to) {
		return fail("aside-taken", to)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return wrapIO(err)
	}
	if err := rename(from, to); err != nil {
		return wrapIO(err)
	}
	if !out {
		// No empty folders of ours left behind.
		for d := filepath.Dir(from); inside(e.asideDir(), d); d = filepath.Dir(d) {
			if os.Remove(d) != nil {
				break
			}
		}
	}
	return nil
}

// HuntRetry prepares the current try again.
func (e *Engine) HuntRetry() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.st.Hunt == nil {
		return nil
	}
	if err := e.checkFree(); err != nil {
		return err
	}
	return e.huntSet()
}

// HuntAnswer takes what happened in DCS and prepares the next try.
func (e *Engine) HuntAnswer(fails bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	h := e.st.Hunt
	if h == nil || h.Phase == "done" {
		return nil
	}
	if err := e.checkFree(); err != nil {
		return err
	}
	if !e.huntReady() {
		return e.huntSet()
	}
	before := *h
	h.Tries++
	in := map[string]bool{}
	for _, t := range h.Testing {
		in[strings.ToLower(t)] = true
	}
	alone := func() { h.Phase, h.Testing = "alone", append([]string{}, h.Suspects...) }
	halves := func() {
		h.Phase = "halves"
		h.Testing = append([]string{}, h.Suspects[:(len(h.Suspects)+1)/2]...)
	}
	switch h.Phase {
	case "none":
		switch {
		case fails:
			h.Phase, h.Result = "done", "others"
		case len(h.Suspects) == 1:
			alone()
		default:
			halves()
		}
	case "halves":
		var left []string
		for _, s := range h.Suspects {
			if in[strings.ToLower(s)] == fails {
				left = append(left, s)
			}
		}
		h.Suspects = left
		switch {
		case len(left) > 1:
			halves()
		case fails:
			h.Phase, h.Result = "done", "found" // it has just failed with nothing else on
		default:
			alone()
		}
	case "alone":
		h.Phase, h.Result = "done", "together"
		if fails {
			h.Result = "found"
		}
	}
	if err := e.save(); err != nil {
		*h = before
		return err
	}
	if h.Phase == "done" {
		return nil // everything comes back when the player chooses how
	}
	return e.huntSet()
}

// HuntEnd puts everything back as it was, except the one found if the player prefers it out.
func (e *Engine) HuntEnd(leaveOut bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	h := e.st.Hunt
	if h == nil {
		return nil
	}
	if err := e.checkFree(); err != nil {
		return err
	}
	out := ""
	if leaveOut && len(h.Suspects) == 1 && h.Phase == "done" {
		out = strings.ToLower(h.Suspects[0])
	}
	h.Testing = []string{}
	for _, m := range h.Mods {
		if strings.ToLower(m) != out {
			h.Testing = append(h.Testing, m)
		}
	}
	for _, p := range h.Loose {
		if "@"+strings.ToLower(p) != out {
			h.Testing = append(h.Testing, "@"+p)
		}
	}
	if err := e.save(); err != nil {
		return err
	}
	if err := e.huntSet(); err != nil {
		return err
	}
	if err := e.reorder(h.Mods); err != nil {
		return err
	}
	if strings.HasPrefix(out, "@") {
		// A mod put by hand that stays out goes to the library, switched off, where it can be seen.
		for _, p := range h.Loose {
			if "@"+strings.ToLower(p) == out {
				if err := e.shelve(p); err != nil {
					return err
				}
			}
		}
	}
	e.st.Hunt = nil
	return e.save()
}

// shelve moves a mod set aside to the library.
func (e *Engine) shelve(rel string) error {
	src := osPath(e.asideDir(), rel)
	if !exists(src) {
		return nil
	}
	name := CleanName(filepath.Base(src))
	for i := 0; exists(filepath.Join(e.cfg.LibSaved, name)) || exists(filepath.Join(e.cfg.LibMain, name)); i++ {
		name = CleanName(filepath.Base(src)) + " " + randomTag()[:4]
	}
	if !sameVolume(src, e.cfg.LibSaved) {
		if err := needRoom(e.cfg.LibSaved, dirSize(src)); err != nil {
			return err
		}
	}
	tmp := filepath.Join(e.cfg.LibSaved, "_tmp-"+randomTag())
	if err := moveDirSafe(src, osPath(tmp, rel), filepath.Join(e.cfg.LibSaved, name), tmp); err != nil {
		return wrapIO(err)
	}
	for d := filepath.Dir(src); inside(e.asideDir(), d); d = filepath.Dir(d) {
		if os.Remove(d) != nil {
			break
		}
	}
	return nil
}

// moveDirSafe takes src to where it ends as part of a new folder: whole there before it leaves here.
func moveDirSafe(src, staged, final, tmp string) error {
	if sameVolume(src, final) {
		if err := os.MkdirAll(filepath.Dir(staged), 0o755); err != nil {
			return err
		}
		if err := rename(src, staged); err != nil {
			os.RemoveAll(tmp)
			return err
		}
		if err := rename(tmp, final); err != nil {
			rename(staged, src)
			return err
		}
		return nil
	}
	files, err := modFilesAll(src)
	if err != nil {
		return err
	}
	for _, f := range files {
		if err := copyFile(osPath(src, f.Path), osPath(staged, f.Path), nil); err != nil {
			os.RemoveAll(tmp)
			return err
		}
	}
	if err := rename(tmp, final); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	return patient(func() error { return os.RemoveAll(src) })
}

// reorder makes the mods that are on win over each other in the given order again.
func (e *Engine) reorder(order []string) error {
	rank := map[string]int{}
	for i, m := range order {
		rank[nameKey(m)] = i
	}
	over := func(m string) bool { // is some mod that should be below m above it, sharing files?
		for i, l := range e.st.Layers {
			if nameKey(l.Mod) != nameKey(m) {
				continue
			}
			for _, x := range e.st.Layers[i+1:] {
				if x.Target != l.Target || nameKey(x.Mod) == nameKey(m) || rank[nameKey(x.Mod)] > rank[nameKey(m)] {
					continue
				}
				for _, f := range l.Files {
					if _, ok := x.find(keyOf(f.Path)); ok {
						return true
					}
				}
			}
		}
		return false
	}
	for _, m := range order {
		if e.layerAny(m) && over(m) {
			if err := e.disable(m); err != nil {
				return err
			}
			if err := e.enable(m); err != nil {
				return err
			}
		}
	}
	// The ones that share nothing can change places in the list without touching any file.
	sort.SliceStable(e.st.Layers, func(i, j int) bool { return rank[nameKey(e.st.Layers[i].Mod)] < rank[nameKey(e.st.Layers[j].Mod)] })
	return nil
}

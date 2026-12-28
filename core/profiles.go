package core

import (
	"path/filepath"
	"reflect"
	"sort"
	"strings"
)

// ProfileView is a profile as the window shows it.
type ProfileView struct {
	Profile
	InUse   bool `json:"inUse"`
	SkinsNo int  `json:"skinsOff"` // skins it leaves off
}

func isLoosePack(mod string) bool { return nameKey(mod) == nameKey(LoosePack) }

func (e *Engine) Profiles() ([]ProfileView, []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []ProfileView{}
	for _, p := range e.st.Profiles {
		v := ProfileView{Profile: p, InUse: e.inUse(p), SkinsNo: len(p.MineOff)}
		for _, l := range p.Off {
			v.SkinsNo += len(l)
		}
		out = append(out, v)
	}
	return out, append([]string{}, e.st.Paused...)
}

// inUse says whether DCS has now exactly what a profile asks for.
func (e *Engine) inUse(p Profile) bool {
	set := func(names []string, has func(string) bool) []string {
		l := []string{}
		for _, n := range names {
			if !isLoosePack(n) && has(n) {
				l = append(l, nameKey(n))
			}
		}
		sort.Strings(l)
		return l
	}
	if !reflect.DeepEqual(set(e.onNames(), func(string) bool { return true }), set(p.Mods, func(m string) bool { return len(e.partsOf(m)) > 0 || e.layerAny(m) })) {
		return false
	}
	if p.V < 2 {
		return true
	}
	for _, m := range p.Mods {
		if isLoosePack(m) {
			continue
		}
		for _, t := range Targets {
			a, b := p.Off[e.offKey(m, t)], e.st.SkinsOff[e.offKey(m, t)]
			if len(a)+len(b) > 0 && !reflect.DeepEqual(a, b) {
				return false
			}
		}
	}
	kept := func(rel string) bool { return exists(osPath(filepath.Join(e.cfg.LibSaved, LoosePack), rel)) }
	for _, s := range p.Mine {
		if !exists(osPath(e.cfg.SavedDir, s)) && kept(s) {
			return false
		}
	}
	for _, s := range p.MineOff {
		if exists(osPath(e.cfg.SavedDir, s)) {
			return false
		}
	}
	return true
}

// SaveProfile stores under a name the mods that are on now, and which of their skins.
func (e *Engine) SaveProfile(name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return err
	}
	if name = strings.TrimSpace(name); name == "" {
		return fail("no-name")
	}
	p := Profile{Name: name, Mods: []string{}, Off: map[string][]string{}, V: 2}
	for _, m := range e.onNames() {
		if isLoosePack(m) {
			continue
		}
		p.Mods = append(p.Mods, m)
		for _, t := range Targets {
			if off := e.st.SkinsOff[e.offKey(m, t)]; len(off) > 0 {
				p.Off[e.offKey(m, t)] = append([]string{}, off...)
			}
		}
	}
	all, err := e.skins()
	if err != nil {
		return err
	}
	for _, s := range all {
		if s.Target != Saved || (s.Mod != "" && !isLoosePack(s.Mod)) {
			continue
		}
		if s.On || s.Elsewhere {
			p.Mine = append(p.Mine, s.Path)
		} else {
			p.MineOff = append(p.MineOff, s.Path)
		}
	}
	for i := range e.st.Profiles {
		if nameKey(e.st.Profiles[i].Name) == nameKey(name) {
			e.st.Profiles[i] = p
			return e.save()
		}
	}
	e.st.Profiles = append(e.st.Profiles, p)
	return e.save()
}

func (e *Engine) DeleteProfile(name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range e.st.Profiles {
		if nameKey(e.st.Profiles[i].Name) == nameKey(name) {
			e.st.Profiles = append(e.st.Profiles[:i], e.st.Profiles[i+1:]...)
			return e.save()
		}
	}
	return nil
}

// ApplyProfile leaves on exactly the mods of the profile, each with the skins it had. It returns the mods no longer in the library.
func (e *Engine) ApplyProfile(name string) (missing []string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return nil, err
	}
	var p *Profile
	for i := range e.st.Profiles {
		if nameKey(e.st.Profiles[i].Name) == nameKey(name) {
			p = &e.st.Profiles[i]
		}
	}
	if p == nil {
		return nil, fail("no-profile", name)
	}
	if err := e.checkFree(); err != nil {
		return nil, err
	}
	// From here on the profile says what is on, not what there was before going online.
	if len(e.st.Online) > 0 {
		defer func() {
			if err == nil {
				e.st.Online = nil
				err = e.save()
			}
		}()
	}
	want := map[string]bool{}
	for _, m := range p.Mods {
		want[nameKey(m)] = true
	}
	on := e.onNames()
	for i := len(on) - 1; i >= 0; i-- {
		if !want[nameKey(on[i])] && !isLoosePack(on[i]) && !e.stuck(on[i]) {
			if err := e.disable(on[i]); err != nil {
				return nil, err
			}
		}
	}
	for _, m := range p.Mods {
		if s := e.setup(m); len(e.partsOf(m)) == 0 || (s != nil && e.stale(s) && !e.layerAny(m)) {
			missing = append(missing, m)
			continue
		}
		if p.V >= 2 && !e.layerAny(m) {
			for _, t := range Targets {
				off := map[string]bool{}
				for _, d := range p.Off[e.offKey(m, t)] {
					off[d] = true
				}
				e.setSkinOff(m, t, off)
			}
		}
		if err := e.enable(m); err != nil {
			return missing, err
		}
	}
	if p.V < 2 {
		return missing, nil
	}
	// What is left: packs that were already on with other skins, and the ones put by hand.
	all, err := e.skins()
	if err != nil {
		return missing, err
	}
	mine := map[string]bool{}
	for _, s := range p.Mine {
		mine[keyOf(s)] = true
	}
	for _, s := range p.MineOff {
		mine[keyOf(s)] = false
	}
	var up, down []string
	for _, s := range all {
		on := s.On
		if s.Mod == "" || isLoosePack(s.Mod) {
			if v, known := mine[keyOf(s.Path)]; known && s.Target == Saved {
				on = v
			}
		} else if want[nameKey(s.Mod)] {
			on = true
			for _, d := range p.Off[e.offKey(s.Mod, s.Target)] {
				on = on && d != keyOf(s.Path)
			}
		}
		if on && !s.On && !s.Elsewhere {
			up = append(up, s.ID)
		} else if !on && s.On {
			down = append(down, s.ID)
		}
	}
	// First on and then off: a skin that lends its textures may come along with another, and the profile has the last word.
	if len(up) > 0 {
		if err := e.setSkins(up, true); err != nil {
			return missing, err
		}
		if all, err = e.skins(); err != nil {
			return missing, err
		}
		for _, s := range all {
			if !s.On || (s.Mod != "" && !isLoosePack(s.Mod) && !want[nameKey(s.Mod)]) {
				continue
			}
			off := false
			if s.Mod == "" || isLoosePack(s.Mod) {
				v, known := mine[keyOf(s.Path)]
				off = known && !v
			} else {
				for _, d := range p.Off[e.offKey(s.Mod, s.Target)] {
					off = off || d == keyOf(s.Path)
				}
			}
			if off {
				down = append(down, s.ID)
			}
		}
	}
	if len(down) > 0 {
		return missing, e.setSkins(down, false)
	}
	return missing, nil
}

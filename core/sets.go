package core

import "strings"

// ---------- online mode ----------

// OnlineOn switches off the mods that may not pass a server's file check, and remembers which.
// Called again while it is on, it adds the ones switched on since.
func (e *Engine) OnlineOn(mods []string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return err
	}
	if len(e.st.Paused) > 0 {
		return fail("paused-first")
	}
	if err := e.checkFree(); err != nil {
		return err
	}
	want, kept := map[string]bool{}, map[string]bool{}
	for _, m := range mods {
		want[nameKey(m)] = true
	}
	for _, m := range e.st.Online {
		kept[nameKey(m)] = true
	}
	var names []string
	for _, m := range e.onNames() {
		// What could not be put back later stays.
		if want[nameKey(m)] && !e.stuck(m) && len(e.partsOf(m)) > 0 {
			names = append(names, m)
			if !kept[nameKey(m)] {
				e.st.Online = append(e.st.Online, m)
			}
		}
	}
	// The list goes first: if this is cut short, going back still knows what was on.
	if err := e.save(); err != nil {
		return err
	}
	for i := len(names) - 1; i >= 0; i-- {
		if err := e.disable(names[i]); err != nil {
			return err
		}
	}
	return nil
}

// OnlineOff puts them back in the same order. It returns the ones that can't be: gone from the library, or made for another DCS.
func (e *Engine) OnlineOff() (missing []string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return nil, err
	}
	for len(e.st.Online) > 0 {
		m := e.st.Online[0]
		if !e.ready(m) {
			missing = append(missing, m)
		} else if err := e.enable(m); err != nil {
			return missing, err
		}
		e.st.Online = e.st.Online[1:]
		if err := e.save(); err != nil {
			return missing, err
		}
	}
	return missing, nil
}

func (e *Engine) ForgetOnline() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.st.Online = nil
	return e.save()
}

// ready: it is on, or it is in the library and can be switched on.
func (e *Engine) ready(mod string) bool {
	s := e.setup(mod)
	return e.layerAny(mod) || (len(e.partsOf(mod)) > 0 && (s == nil || !e.stale(s)))
}

// ---------- groups ----------

// Group is some mods under a name, switched on or off together. The rest of the mods are not touched.
type Group struct {
	Name string   `json:"name"`
	Mods []string `json:"mods"`
}

// Sets returns the mods that the online mode has off, and the groups.
func (e *Engine) Sets() ([]string, []Group) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string{}, e.st.Online...), append([]Group{}, e.st.Groups...)
}

func (e *Engine) group(name string) int {
	for i, g := range e.st.Groups {
		if nameKey(g.Name) == nameKey(name) {
			return i
		}
	}
	return -1
}

// SaveGroup makes a group, or changes the one called old.
func (e *Engine) SaveGroup(old, name string, mods []string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if name = strings.TrimSpace(name); name == "" {
		return fail("no-name")
	}
	at := -1
	if old != "" {
		at = e.group(old)
	}
	if i := e.group(name); i >= 0 && i != at {
		return fail("group-taken", name)
	}
	g := Group{Name: name, Mods: append([]string{}, mods...)}
	if at >= 0 {
		e.st.Groups[at] = g
	} else {
		e.st.Groups = append(e.st.Groups, g)
	}
	return e.save()
}

// DeleteGroup forgets the group. Its mods stay as they are.
func (e *Engine) DeleteGroup(name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if i := e.group(name); i >= 0 {
		e.st.Groups = append(e.st.Groups[:i:i], e.st.Groups[i+1:]...)
	}
	return e.save()
}

// SetGroup switches all of a group. It returns the mods it had to leave as they were.
func (e *Engine) SetGroup(name string, on bool) (left []string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return nil, err
	}
	if err := e.checkFree(); err != nil {
		return nil, err
	}
	i := e.group(name)
	if i < 0 {
		return nil, fail("no-group", name)
	}
	mods := e.st.Groups[i].Mods
	if on {
		for _, m := range mods {
			if e.layerAny(m) {
				continue
			}
			if !e.ready(m) || e.already(m) {
				left = append(left, m)
				continue
			}
			if err := e.enable(m); err != nil {
				return left, err
			}
		}
		return left, nil
	}
	for i := len(mods) - 1; i >= 0; i-- {
		if e.stuck(mods[i]) {
			left = append(left, mods[i])
		} else if err := e.disable(mods[i]); err != nil {
			return left, err
		}
	}
	return left, nil
}

// already: its files are in DCS, but it was not this manager that put them there.
func (e *Engine) already(mod string) bool {
	parts := map[Target]scanned{}
	for _, t := range e.partsOf(mod) {
		if s, err := scan(osPath(e.cfg.Lib(t), mod)); err == nil {
			parts[t] = s
		}
	}
	return e.elsewhere(parts)
}

func without(list []string, mod string) (out []string) {
	for _, m := range list {
		if nameKey(m) != nameKey(mod) {
			out = append(out, m)
		}
	}
	return
}

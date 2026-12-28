package core

import (
	"archive/zip"
	"bufio"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Reason is one kind of thing the DCS log says against a mod.
type Reason struct {
	Kind  string   `json:"kind"` // crash, dll, lua, skipped, files, dup, nested
	Count int      `json:"count"`
	Lines []string `json:"lines"` // a few, as DCS wrote them
	Arg   string   `json:"arg"`
}

// Suspect is a mod the log names.
type Suspect struct {
	Name    string   `json:"name"`
	Mod     string   `json:"mod"`   // its name in the library, or ""
	Path    string   `json:"path"`  // where it is in Saved Games, when it was put by hand
	Level   int      `json:"level"` // 3: in the crash itself; 2: part of it did not load; 1: minor
	On      bool     `json:"on"`
	Reasons []Reason `json:"reasons"`
}

// Report is what one DCS session left written.
type Report struct {
	ID       string    `json:"id"`
	Empty    bool      `json:"empty"`
	Start    time.Time `json:"start"`
	DCS      string    `json:"dcs"`
	Ended    bool      `json:"ended"`  // DCS closed its log
	Cause    string    `json:"cause"`  // "" when it did not crash; memory, mod, module, driver, unknown
	Module   string    `json:"module"` // the official module or the driver file
	Crash    []string  `json:"crash"`
	Suspects []Suspect `json:"suspects"`
	Noise    int       `json:"noise"` // errors that say nothing about a mod
}

// Session is one of the logs DCS keeps.
type Session struct {
	ID      string    `json:"id"` // file name
	At      time.Time `json:"at"`
	Crashed bool      `json:"crashed"`
}

var crashZipRe = regexp.MustCompile(`(?i)^dcs\.log-\d{8}-\d{6}\.zip$`)

// Sessions lists the logs in Saved Games, newest first. DCS packs one in a zip each time it crashes.
func (e *Engine) Sessions() []Session {
	dir := filepath.Join(e.Config().SavedDir, "Logs")
	out := []Session{}
	list, _ := os.ReadDir(dir)
	for _, d := range list {
		n := strings.ToLower(d.Name())
		z := crashZipRe.MatchString(n)
		if !d.Type().IsRegular() || !(z || n == "dcs.log" || n == "dcs.log.old") {
			continue
		}
		if st, err := d.Info(); err == nil && st.Size() > 0 {
			if z {
				// Some are cut short by the crash itself.
				r, err := zip.OpenReader(filepath.Join(dir, d.Name()))
				if err != nil {
					continue
				}
				r.Close()
			}
			out = append(out, Session{d.Name(), st.ModTime(), z})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}

const maxLog = 200 << 20

func openLog(dir, id string) (io.ReadCloser, error) {
	low := strings.ToLower(id)
	p := filepath.Join(dir, id)
	if !crashZipRe.MatchString(low) {
		if low != "dcs.log" && low != "dcs.log.old" {
			return nil, fail("no-mod", id)
		}
		return os.Open(p)
	}
	z, err := zip.OpenReader(p)
	if err != nil {
		return nil, err
	}
	for _, f := range z.File {
		if strings.HasSuffix(strings.ToLower(f.Name), ".log") {
			r, err := f.Open()
			if err != nil {
				break
			}
			return struct {
				io.Reader
				io.Closer
			}{r, z}, nil
		}
	}
	z.Close()
	return nil, fail("no-mod", id)
}

// Diagnose reads one of the logs and says what it holds against each mod. id "" is the newest.
func (e *Engine) Diagnose(id string) (*Report, error) {
	if id == "" {
		s := e.Sessions()
		if len(s) == 0 {
			return &Report{Empty: true, Crash: []string{}, Suspects: []Suspect{}}, nil
		}
		id = s[0].ID
	}
	r, err := openLog(filepath.Join(e.Config().SavedDir, "Logs"), id)
	if err != nil {
		return nil, wrapIO(err)
	}
	defer r.Close()
	e.mu.Lock()
	defer e.mu.Unlock()
	rep := readLog(io.LimitReader(r, maxLog), e.whose())
	rep.ID = id
	rep.Suspects = append(rep.Suspects, e.nested(rep.Suspects)...)
	return rep, nil
}

// whose knows which mod a path or a name of the log belongs to.
type whose struct {
	dir     string
	saved   string // the Saved Games folder, as the log is compared: lower case, forward slashes
	main    string
	folders map[string]*Suspect // mods/aircraft/x
	files   map[string]*Suspect // scripts/hooks/x.lua
	ids     map[string]*Suspect
}

func slashed(s string) string {
	s = strings.ToLower(strings.ReplaceAll(s, `\`, "/"))
	for strings.Contains(s, "//") {
		s = strings.ReplaceAll(s, "//", "/")
	}
	return s
}

func pluginDir(key string) string {
	if p := strings.SplitN(key, "/", 4); len(p) == 4 && p[0] == "mods" {
		return strings.Join(p[:3], "/")
	}
	return ""
}

func (e *Engine) whose() *whose {
	w := &whose{dir: e.cfg.SavedDir, saved: slashed(e.cfg.SavedDir), main: slashed(e.cfg.MainDir), folders: map[string]*Suspect{}, files: map[string]*Suspect{}, ids: map[string]*Suspect{}}
	// The ones that are off go first, so that one that is on takes the place of another copy of it.
	list, _ := os.ReadDir(e.cfg.LibSaved)
	for _, on := range []bool{false, true} {
		for _, d := range list {
			if !d.IsDir() || strings.HasPrefix(d.Name(), ".") || strings.HasPrefix(d.Name(), "_") || (e.layer(d.Name(), Saved) != nil) != on {
				continue
			}
			s, err := scan(filepath.Join(e.cfg.LibSaved, d.Name()))
			if err != nil {
				continue
			}
			m := &Suspect{Name: d.Name(), Mod: d.Name(), On: on}
			for _, f := range s.files {
				k := keyOf(f.Path)
				if p := pluginDir(k); p != "" {
					w.folders[p] = m
				} else if strings.HasPrefix(k, "scripts/") {
					w.files[k] = m
				}
			}
			for _, id := range s.ids {
				w.ids[strings.ToLower(id)] = m
			}
		}
	}
	for _, l := range e.loose() {
		m := &Suspect{Name: l.Name, Path: l.Path, On: true}
		w.folders[keyOf(l.Path)] = m
		if l.ID != "" {
			w.ids[strings.ToLower(l.ID)] = m
		}
	}
	return w
}

var savedAnyRe = regexp.MustCompile(`saved games/[^/"']+/`)

// inSaved finds, in a line already slashed, a path inside Saved Games and gives what comes after it.
func (w *whose) inSaved(low string) (rest string, ok bool) {
	if w.saved != "" {
		if i := strings.Index(low, w.saved+"/"); i >= 0 {
			return low[i+len(w.saved)+1:], true
		}
	}
	if m := savedAnyRe.FindStringIndex(low); m != nil {
		return low[m[1]:], true
	}
	return "", false
}

func (w *whose) byLine(low string) *Suspect {
	rest, ok := w.inSaved(low)
	if !ok {
		return nil
	}
	if i := strings.IndexAny(rest, "\"'|<>"); i >= 0 {
		rest = rest[:i]
	}
	p := strings.SplitN(rest, "/", 4)
	switch {
	case p[0] == "mods" && len(p) == 4:
		k := strings.Join(p[:3], "/")
		if w.folders[k] == nil {
			w.folders[k] = &Suspect{Name: p[2], Path: ""} // no longer there
		}
		return w.folders[k]
	case p[0] == "scripts" && strings.Contains(rest, ".lua"):
		k := rest[:strings.Index(rest, ".lua")+4]
		if w.files[k] == nil {
			w.files[k] = &Suspect{Name: path.Base(k), Path: k, On: exists(under(w.dir, k))}
		}
		return w.files[k]
	}
	return nil
}

var (
	logLineRe  = regexp.MustCompile(`^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d)\.\d+\s+([A-Z_]+)\s+(\S*)\s*\(([^)]*)\):\s?(.*)$`)
	logOpenRe  = regexp.MustCompile(`^=== Log opened UTC (\d{4}-\d\d-\d\d \d\d:\d\d:\d\d)`)
	logDCSRe   = regexp.MustCompile(`DCS/(\d+(?:\.\d+)+)`)
	codeRe     = regexp.MustCompile(`^# ([0-9A-Fa-f]{8}) (\w+) at `)
	frameRe    = regexp.MustCompile(`^(?:0x)?[0-9A-Fa-f]{8,16} \(([^)]+)\)`)
	loadedRe   = regexp.MustCompile(`^(.+[\\/]([^\\/]+)\.(?i:dll|exe)), \d+ bytes`)
	pluginRe   = regexp.MustCompile(`^plugin: (SKIPPED )?'?(.+?)'?(?:: (.*)| unit replace (.*))$`)
	luaErrRe   = regexp.MustCompile(`\.lua"?\]?:\d+:`)
	driverRe   = regexp.MustCompile(`(?i)^(amdxx|amdxc|atidxx|atiumd|nvwgf|nvlddmkm|nvoglv|nvgpucomp|igd|igc|d3d1[12]|d3d12core|dxgi)`)
	negativeRe = regexp.MustCompile(`negative (weight|drag) of payload`)
	junkRe     = regexp.MustCompile(`(desktop\.ini|thumbs\.db|\.ds_store)`)
)

func readLog(r io.Reader, w *whose) *Report {
	rep := &Report{Crash: []string{}, Suspects: []Suspect{}}
	type tally struct {
		who   *Suspect
		kinds map[string]*Reason
		order []string
	}
	by := map[*Suspect]*tally{}
	var order []*Suspect
	blame := func(s *Suspect, kind, line, arg string) {
		if s == nil {
			return
		}
		t := by[s]
		if t == nil {
			t = &tally{who: s, kinds: map[string]*Reason{}}
			by[s] = t
			order = append(order, s)
		}
		k := t.kinds[kind]
		if k == nil {
			k = &Reason{Kind: kind, Lines: []string{}, Arg: arg}
			t.kinds[kind] = k
			t.order = append(t.order, kind)
		}
		k.Count++
		if line = strings.TrimSpace(line); len(k.Lines) < 4 && line != "" {
			if r := []rune(line); len(r) > 400 {
				line = string(r[:400]) + "…"
			}
			for _, l := range k.Lines {
				if l == line {
					return
				}
			}
			k.Lines = append(k.Lines, line)
		}
	}

	var frames []string         // files of the crash stack, from the top
	var lastErr string          // the kind of the last thing an error line said, for the lines that hang from it
	dlls := map[string]string{} // name without .dll → full path, slashed
	inCrash, memory := false, false
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimRight(strings.ToValidUTF8(line, "?"), "\r\n")
			if m := logOpenRe.FindStringSubmatch(line); m != nil {
				rep.Start, _ = time.Parse("2006-01-02 15:04:05", m[1])
				// A new DCS wrote after an old one: only the last counts.
				rep.Ended = false
			}
			if strings.HasPrefix(line, "=== Log closed") {
				rep.Ended = true
			}
			level, msg := "", line
			if m := logLineRe.FindStringSubmatch(line); m != nil {
				level, msg = m[2], m[5]
				if rep.Start.IsZero() {
					rep.Start, _ = time.Parse("2006-01-02 15:04:05", m[1])
				}
			}
			if rep.DCS == "" {
				if m := logDCSRe.FindStringSubmatch(msg); m != nil {
					rep.DCS = m[1]
				}
			}
			switch {
			case codeRe.MatchString(msg) && len(frames) == 0:
				inCrash = true
				rep.Crash = append(rep.Crash, msg)
			case inCrash && frameRe.MatchString(msg):
				frames = append(frames, frameRe.FindStringSubmatch(msg)[1])
				if len(rep.Crash) < 14 {
					rep.Crash = append(rep.Crash, msg)
				}
				if strings.Contains(msg, "out_of_memory") {
					memory = true
				}
			default:
				if len(frames) > 0 {
					inCrash = false
				}
				if m := loadedRe.FindStringSubmatch(msg); m != nil {
					dlls[strings.ToLower(m[2])] = slashed(m[1])
					break
				}
				if m := pluginRe.FindStringSubmatch(msg); m != nil {
					s := w.ids[strings.ToLower(m[2])]
					if m[1] != "" {
						blame(s, "skipped", msg, m[3])
					} else if level == "ERROR" && strings.HasSuffix(m[4], "not allowed") {
						blame(s, "dup", msg, "")
					}
					break
				}
				hangs := level == "" && lastErr != "" && (strings.HasPrefix(line, "\t") || strings.HasPrefix(line, " "))
				if level != "" {
					lastErr = ""
				}
				if !strings.HasPrefix(level, "ERROR") && level != "ALERT" && !hangs {
					break
				}
				low := slashed(msg)
				if negativeRe.MatchString(low) || junkRe.MatchString(low) {
					rep.Noise++
					break
				}
				kind := "files"
				switch {
				case hangs:
					kind = lastErr
				case strings.Contains(low, "failed to load") && strings.Contains(low, ".dll"):
					kind = "dll"
				case luaErrRe.MatchString(msg), strings.Contains(low, "syntax error"), strings.Contains(low, "can't execute"), strings.Contains(low, "cannot execute"):
					kind = "lua"
				}
				if s := w.byLine(low); s != nil {
					if i := strings.Index(strings.ToLower(msg), s.Name); i >= 0 && s.Mod == "" && i+len(s.Name) <= len(msg) {
						s.Name = msg[i : i+len(s.Name)] // with its capitals
					}
					blame(s, kind, msg, "")
				} else if !hangs {
					rep.Noise++
				}
				if level != "" && kind == "lua" {
					lastErr = "lua"
				}
			}
		}
		if err != nil {
			break
		}
	}

	if len(frames) > 0 || inCrash {
		rep.Cause = "unknown"
		for i, f := range frames {
			p := dlls[strings.ToLower(strings.TrimSuffix(strings.ToLower(f), ".dll"))]
			if s := w.byLine(p); s != nil {
				rep.Cause, rep.Module = "mod", f
				blame(s, "crash", rep.Crash[min(i+1, len(rep.Crash)-1)], f)
				break
			}
			if rep.Cause == "unknown" {
				if m := pluginDir(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(p, w.main), "/"), "core")); w.main != "" && strings.HasPrefix(p, w.main+"/") && strings.HasPrefix(m, "mods/aircraft/") {
					rep.Cause, rep.Module = "module", path.Base(m)
				} else if i < 3 && driverRe.MatchString(f) {
					rep.Cause, rep.Module = "driver", f
				}
			}
		}
		if memory {
			// Whatever was running when the memory ran out is only where it was noticed.
			rep.Cause, rep.Module = "memory", ""
		}
	}
	for _, s := range order {
		t := by[s]
		x := *s
		x.Reasons = nil
		for _, k := range t.order {
			r := *t.kinds[k]
			lv := 1
			switch k {
			case "crash":
				lv = 3
				if memory {
					continue
				}
			case "dll", "lua", "skipped":
				lv = 2
			}
			x.Level = max(x.Level, lv)
			x.Reasons = append(x.Reasons, r)
		}
		if len(x.Reasons) > 0 {
			sort.SliceStable(x.Reasons, func(i, j int) bool { return reasonRank[x.Reasons[i].Kind] > reasonRank[x.Reasons[j].Kind] })
			rep.Suspects = append(rep.Suspects, x)
		}
	}
	sort.SliceStable(rep.Suspects, func(i, j int) bool { return rep.Suspects[i].Level > rep.Suspects[j].Level })
	return rep
}

var reasonRank = map[string]int{"crash": 9, "dll": 8, "skipped": 7, "nested": 6, "lua": 5, "files": 2, "dup": 1}

// nested finds mods that are on but one folder too deep: DCS does not see them, and its log says nothing.
func (e *Engine) nested(have []Suspect) (out []Suspect) {
	for _, l := range e.st.Layers {
		if l.Target != Saved {
			continue
		}
		at := map[string]bool{}     // folders with their entry.lua in place
		deep := map[string]string{} // the ones with it further down
		for _, f := range l.Files {
			k := keyOf(f.Path)
			if d := pluginDir(k); d != "" && path.Base(k) == "entry.lua" {
				if strings.Count(k, "/") == 3 {
					at[d] = true
				} else if strings.Count(k, "/") == 4 {
					deep[d] = path.Dir(f.Path)
				}
			}
		}
		for d, p := range deep {
			if !at[d] {
				out = append(out, Suspect{Name: l.Mod, Mod: l.Mod, On: true, Level: 2, Reasons: []Reason{{Kind: "nested", Count: 1, Lines: []string{p}}}})
				break
			}
		}
	}
	return
}

// VariantArg is what DCS needs to start with a Saved Games folder that is not its usual one.
func (e *Engine) variantArg() string {
	c := e.cfg
	usual := "DCS"
	if b, err := os.ReadFile(filepath.Join(c.MainDir, "dcs_variant.txt")); err == nil {
		if v := strings.TrimSpace(string(b)); v != "" {
			usual += "." + v
		}
	}
	name := filepath.Base(c.SavedDir)
	if strings.EqualFold(name, usual) || !strings.EqualFold(filepath.Clean(filepath.Dir(c.SavedDir)), filepath.Clean(savedGamesRoot())) || strings.ContainsAny(name, `"`) {
		return ""
	}
	return "-w " + strconv.Quote(name)
}

// Launcher says how to start DCS.
func (e *Engine) Launcher() (exe, args string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkFree(); err != nil {
		return "", "", err
	}
	for _, d := range []string{"bin", "bin-mt"} {
		if p := filepath.Join(e.cfg.MainDir, d, "DCS.exe"); e.cfg.MainDir != "" && exists(p) {
			return p, e.variantArg(), nil
		}
	}
	return "", "", fail("no-dcs", e.cfg.MainDir)
}

package core

import (
	"net/url"
	"regexp"
	"strings"
)

// HangarMod is a mod of «My hangar», the list that modhangar.com keeps in the player's browser.
type HangarMod struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

// The list travels inside the address itself: h=<mod>[@<version>],… The site writes and reads the same (src/lib/hangarlink.ts).
var (
	hangarList = regexp.MustCompile(`[#?&]h=([^&\s"'<>]*)`)
	hangarID   = regexp.MustCompile(`^[a-z0-9-]+$`)
	hangarSep  = regexp.MustCompile(`(?i),|%2C`)
	hangarAt   = regexp.MustCompile(`(?i)@|%40`)
)

const hangarMax = 300

// WriteHangar turns a list of mods into what goes after the address of «My hangar».
func WriteHangar(mods []HangarMod) string {
	var b []string
	for _, m := range mods {
		s := m.ID
		if m.Version != "" {
			// A comma or an @ would cut the list, even escaped.
			s += "@" + strings.ReplaceAll(url.QueryEscape(strings.NewReplacer(",", " ", "@", " ").Replace(m.Version)), "+", "%20")
		}
		b = append(b, s)
	}
	return "h=" + strings.Join(b, ",")
}

// ReadHangar finds the list in a link, also when there is other text around it. It is false if there is none.
func ReadHangar(text string) ([]HangarMod, bool) {
	m := hangarList.FindStringSubmatch(text)
	if m == nil {
		return nil, false
	}
	out, seen := []HangarMod{}, map[string]bool{}
	for _, raw := range hangarSep.Split(m[1], hangarMax+1) {
		if len(out) == hangarMax {
			break
		}
		p := hangarAt.Split(raw, 3)
		if !hangarID.MatchString(p[0]) || seen[p[0]] {
			continue
		}
		seen[p[0]] = true
		x := HangarMod{ID: p[0]}
		if len(p) > 1 {
			if v, err := url.PathUnescape(p[1]); err == nil {
				if r := []rune(v); len(r) > 40 {
					v = string(r[:40])
				}
				x.Version = v
			}
		}
		out = append(out, x)
	}
	return out, true
}

package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Text struct {
	En string `json:"en"`
	Es string `json:"es"`
}

// Entry is a mod as Modhangar publishes it (https://modhangar.com/api/mods.json).
type Entry struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Author    string `json:"author"`
	Type      string `json:"type"`
	Upcoming  bool   `json:"upcoming"`
	Paused    bool   `json:"paused"`
	Version   string `json:"version"`
	Released  string `json:"released"`
	Summary   Text   `json:"summary"`
	Download  string `json:"download"`
	Install   string `json:"install"`
	Integrity string `json:"integrity"`
	Requires  []struct {
		Name string `json:"name"`
		Mod  string `json:"mod"`
		Paid bool   `json:"paid"`
	} `json:"requires"`
	DcsIds []string `json:"dcsIds"`
	Page   Text     `json:"page"`
	Image  string   `json:"image"`
	Direct bool     `json:"direct"` // the manager can download it on its own
	// Its author's own program or script puts it in DCS. The manager never runs it.
	Installer bool `json:"installer"`
	Fetch     bool `json:"fetch"` // and the manager can download that program
	// A script to run by hand once the mod is in its folder.
	Script string `json:"script"`
}

// ownScript: the script goes inside the mod's folder, and only works from there.
var ownScript = map[string]string{"f-15c-sit-ww": "INSTALL.bat"}

// ownInstaller are those mods, read from the install steps of their pages on 26 December 2026. The website's list doesn't say it yet.
var ownInstaller = map[string]bool{
	"atmos-x": true, "dcs-ilarts": true, "dcs-the-way": true, "dcs-wm": true, "edward-mosquito": true, "f-14bu-hmd": true, "f-15c-dl": true,
	"f-16v-pobit": true, "f-35": true, "f-4e-modern-avionics": true, "mq-9-reaper": true, "nightzim-boommod-x": true, "sls-collar": true, "su-25a-phone-nav": true, "typhoon-fgr4": true,
}

// Family says whether one page stands for several mods that live side by side, as the asset packs of one author do:
// their name in DCS changes in the middle, and not only in the version at the end.
func (m *Entry) Family() bool {
	for _, p := range m.DcsIds {
		if i := strings.Index(p, "*"); i >= 0 && i < len(p)-1 {
			return true
		}
	}
	return false
}

type Catalog struct {
	Updated  string   `json:"updated"`
	Featured []string `json:"featured"` // the mods of the front page of the website
	Mods     []Entry  `json:"mods"`
}

const agent = "dcs-mod-manager"

// CatalogURL is changed in tests.
var CatalogURL = "https://modhangar.com/api/mods.json"

var client = &http.Client{Timeout: 30 * time.Second}

func ParseCatalog(b []byte) (*Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	if len(c.Mods) == 0 {
		return nil, fail("bad-catalog")
	}
	for i := range c.Mods {
		m := &c.Mods[i]
		_, _, ok := repoOf(m.Download)
		m.Installer = m.Installer || ownInstaller[m.ID]
		m.Script = ownScript[m.ID]
		m.Fetch = ok && m.Installer && !m.Paused && !m.Upcoming
		m.Direct = ok && !m.Installer && !m.Paused && !m.Upcoming && (m.Install == "saved-games" || m.Install == "main-folder")
	}
	return &c, nil
}

// LoadCatalog reads the last one saved, or the one that came with the program.
func LoadCatalog(dir string, builtin []byte) *Catalog {
	c, _ := ParseCatalog(builtin)
	if b, err := os.ReadFile(filepath.Join(dir, "catalog.json")); err == nil {
		if saved, err := ParseCatalog(b); err == nil && (c == nil || saved.Updated > c.Updated) {
			return saved
		}
	}
	if c == nil {
		c = &Catalog{}
	}
	return c
}

// FetchCatalog brings today's from Modhangar.
func FetchCatalog(dir string) (*Catalog, error) {
	b, err := get(context.Background(), CatalogURL, 32<<20)
	if err != nil {
		return nil, err
	}
	c, err := ParseCatalog(b)
	if err != nil {
		return nil, err
	}
	tmp := filepath.Join(dir, "catalog.json.tmp")
	if os.WriteFile(tmp, b, 0o644) == nil {
		os.Rename(tmp, filepath.Join(dir, "catalog.json"))
	}
	return c, nil
}

func get(ctx context.Context, u string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", agent)
	r, err := client.Do(req)
	if err != nil {
		return nil, fail("offline")
	}
	defer r.Body.Close()
	switch {
	case r.StatusCode == 403 || r.StatusCode == 429:
		return nil, fail("too-many")
	case r.StatusCode != 200:
		return nil, fail("http", strconv.Itoa(r.StatusCode))
	}
	return io.ReadAll(io.LimitReader(r.Body, max))
}

func (c *Catalog) Get(id string) *Entry {
	for i := range c.Mods {
		if c.Mods[i].ID == id {
			return &c.Mods[i]
		}
	}
	return nil
}

func (m *Entry) Target() Target {
	switch m.Install {
	case "main-folder":
		return Main
	case "saved-games":
		return Saved
	}
	return ""
}

var (
	parens  = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]`)
	notWord = regexp.MustCompile(`[^a-z0-9]+`)
	accents = strings.NewReplacer("á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n")
)

func norm(s string) string { return notWord.ReplaceAllString(accents.Replace(strings.ToLower(s)), "") }

// Match finds the page of a mod. It only answers when it is certain: by the name DCS gives it, or by the same name.
func (c *Catalog) Match(name string, ids []string) string {
	hit := map[string]bool{}
	for _, m := range c.Mods {
		for _, pat := range m.DcsIds {
			re := regexp.MustCompile("(?i)^" + strings.ReplaceAll(regexp.QuoteMeta(pat), `\*`, ".*") + "$")
			for _, id := range ids {
				if re.MatchString(strings.TrimSpace(id)) {
					hit[m.ID] = true
				}
			}
		}
	}
	if len(hit) == 1 {
		for id := range hit {
			return id
		}
	}
	short := func(n string) string { return norm(parens.ReplaceAllString(n, "")) }
	same := func(mine []string, theirs func(*Entry) []string) string {
		found := ""
		for i := range c.Mods {
			m := &c.Mods[i]
			for _, a := range theirs(m) {
				for _, n := range mine {
					if len(n) >= 3 && a == n && found != m.ID {
						if found != "" {
							return "" // two mods with that name: better not to guess
						}
						found = m.ID
					}
				}
			}
		}
		return found
	}
	if f := same([]string{norm(name), norm(tidyName(name))}, func(m *Entry) []string { return []string{norm(m.ID), norm(m.Name)} }); f != "" {
		return f
	}
	return same([]string{norm(tidyName(name)), short(tidyName(name))}, func(m *Entry) []string {
		all := []string{short(m.Name)}
		if _, repo, ok := repoOf(m.Download); ok {
			all = append(all, norm(repo))
		}
		return all
	})
}

// Arrived says which mod a file is, when it came while others were awaited. installed holds the names DCS gives the awaited ones
// that are already in the library. maybe lists the awaited ones it could be when nothing tells, and the player should be asked.
func (c *Catalog) Arrived(awaited []string, name string, ids []string, installed map[string][]string) (id string, maybe []string) {
	if found := c.Match(name, ids); found != "" {
		return found, nil
	}
	for _, a := range awaited {
		e := c.Get(a)
		if e == nil {
			continue
		}
		if SharesID(ids, installed[a]) {
			return a, nil
		}
		if len(ids) == 0 || len(e.DcsIds) == 0 { // otherwise DCS knows them by different names
			maybe = append(maybe, a)
		}
	}
	return "", maybe
}

// SharesID says whether two mods give DCS the same name.
func SharesID(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x != "" && strings.EqualFold(strings.TrimSpace(x), strings.TrimSpace(y)) {
				return true
			}
		}
	}
	return false
}

// ---------- versions ----------

var digits = regexp.MustCompile(`\d+`)

func numbers(v string) (out []int) {
	for _, d := range digits.FindAllString(v, -1) {
		n, err := strconv.Atoi(d)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	return
}

func compareVersions(a, b string) (int, bool) {
	x, y := numbers(a), numbers(b)
	if len(x) == 0 || len(y) == 0 {
		return 0, false
	}
	for i := 0; i < len(x) || i < len(y); i++ {
		var p, q int
		if i < len(x) {
			p = x[i]
		}
		if i < len(y) {
			q = y[i]
		}
		if p != q {
			if p < q {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}

// UpdateState says whether there is a newer version: "new", "ok" or "" when it can't be known.
func UpdateState(m Meta, c *Entry) string {
	if c == nil || c.Upcoming || c.Family() {
		return ""
	}
	if m.Version != "" && c.Version != "" {
		if strings.EqualFold(m.Version, c.Version) {
			return "ok"
		}
		if d, ok := compareVersions(m.Version, c.Version); ok {
			if d < 0 {
				return "new"
			}
			return "ok"
		}
	}
	if day, err := time.Parse("2006-01-02", c.Released); err == nil && !m.Installed.IsZero() && day.After(m.Installed) {
		return "new"
	}
	return ""
}

// ---------- GitHub ----------

// GitHubAPI is changed in tests.
var GitHubAPI = "https://api.github.com"
var gitHubHosts = map[string]bool{"github.com": true}

func repoOf(link string) (owner, repo string, ok bool) {
	u, err := url.Parse(link)
	if err != nil || u.Host != "github.com" {
		return
	}
	p := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(p) == 2 || (len(p) > 2 && p[2] == "releases") {
		return p[0], p[1], true
	}
	return
}

// Asset is a file of a GitHub release.
type Asset struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Size int64  `json:"size"`

	digest string // GitHub's fingerprint of the file
}

type Release struct {
	Version string  `json:"version"`
	Date    string  `json:"date"`
	Assets  []Asset `json:"assets"`

	tag string
	pre bool
}

// A file that only changes part of a mod («X_3.4.3_changes.zip»), going by its name.
var patchName = regexp.MustCompile(`(?i)(^|[^a-z])(changes|patch|hotfix|fix)([^a-z]|$)`)

// IsPatch says whether a file seems to hold only part of a mod.
func IsPatch(file string) bool { return patchName.MatchString(filepath.Base(file)) }

// One piece of an archive split in several.
var splitPart = regexp.MustCompile(`(?i)(\.(zip|7z|rar)\.\d+|\.part\d+\.rar|\.z\d\d)$`)

// LatestRelease asks GitHub for the files of the last version. want is the version on the mod's page, if known.
// It never falls back to an older one: when the last can't be installed from here, the player goes to the author's page.
func LatestRelease(link string, programs bool, want string) (*Release, error) {
	owner, repo, ok := repoOf(link)
	if !ok {
		return nil, fail("not-direct")
	}
	b, err := get(context.Background(), fmt.Sprintf("%s/repos/%s/%s/releases?per_page=10", GitHubAPI, url.PathEscape(owner), url.PathEscape(repo)), 16<<20)
	if err != nil {
		return nil, err
	}
	var list []struct {
		Tag    string `json:"tag_name"`
		Draft  bool   `json:"draft"`
		Pre    bool   `json:"prerelease"`
		Date   string `json:"published_at"`
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
			Size int64  `json:"size"`
			Sum  string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fail("http", "json")
	}
	sort.SliceStable(list, func(i, j int) bool { return !list[i].Pre && list[j].Pre })
	var last *Release
	for _, r := range list {
		if r.Draft {
			continue
		}
		out := &Release{Version: strings.TrimPrefix(strings.TrimPrefix(r.Tag, "v"), "V"), Date: r.Date, tag: r.Tag, pre: r.Pre}
		for _, a := range r.Assets {
			if splitPart.MatchString(a.Name) {
				out.Assets = nil
				break
			}
			if (IsArchive(a.Name) && !IsPatch(a.Name)) || (programs && IsProgram(a.Name)) {
				out.Assets = append(out.Assets, Asset{a.Name, a.URL, a.Size, a.Sum})
			}
		}
		if last == nil {
			last = out
			if d, ok := compareVersions(out.Version, want); !ok || d >= 0 {
				break
			}
			continue
		}
		// The page follows the trial versions when the last finished one is older.
		if d, ok := compareVersions(out.Version, want); ok && d >= 0 && len(out.Assets) > 0 {
			last = out
			break
		}
	}
	if last == nil || len(last.Assets) == 0 {
		return nil, fail("not-direct")
	}
	return last, nil
}

// Download brings a file of a release next to the library. The caller deletes its folder.
func (e *Engine) Download(ctx context.Context, a Asset) (string, error) {
	u, err := url.Parse(a.URL)
	if err != nil || !gitHubHosts[u.Hostname()] {
		return "", fail("not-direct")
	}
	dir := e.tmpDir("dl")
	if err := needRoom(dir, a.Size); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", wrapIO(err)
	}
	file := filepath.Join(dir, CleanName(filepath.Base(a.Name)))
	err = func() error {
		req, err := http.NewRequestWithContext(ctx, "GET", a.URL, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", agent)
		r, err := (&http.Client{}).Do(req) // no time limit: some mods are several gigabytes
		if err != nil {
			return fail("offline")
		}
		defer r.Body.Close()
		if r.StatusCode != 200 {
			return fail("http", strconv.Itoa(r.StatusCode))
		}
		w, err := os.Create(file)
		if err != nil {
			return wrapIO(err)
		}
		var did int64
		n, err := io.CopyBuffer(struct{ io.Writer }{&counter{w, func(n int64) {
			did += n
			if a.Size > 0 {
				e.prog("download", a.Name, float64(did)/float64(a.Size))
			}
		}}}, struct{ io.Reader }{r.Body}, make([]byte, 1<<20))
		if cerr := w.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			if ctx.Err() != nil {
				return fail("cancelled")
			}
			if err = wrapIO(err); strings.HasPrefix(err.Error(), "disk-full") {
				return err
			}
			return fail("offline")
		}
		if a.Size > 0 && n != a.Size {
			return fail("offline")
		}
		return nil
	}()
	if err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return file, nil
}

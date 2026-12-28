package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modhangar-manager/core"
)

type fakeHost struct {
	Host
	notices []string
	fail    error
	login   []bool
	muted   bool
	shown   int
	opened  string
}

func (f *fakeHost) Muted() bool      { return f.muted }
func (f *fakeHost) OpenURL(u string) { f.opened = u }
func (f *fakeHost) Show()            { f.shown++ }
func (f *fakeHost) Emit(string, any) {}
func (f *fakeHost) Links(bool) error { return nil }
func (f *fakeHost) AtLogin(on bool) error {
	f.login = append(f.login, on)
	return f.fail
}
func (f *fakeHost) Notify(title, text string) error {
	if f.fail != nil {
		return f.fail
	}
	if f.muted {
		return os.ErrInvalid
	}
	f.notices = append(f.notices, title+" | "+text)
	return nil
}
func (f *fakeHost) take() string {
	l := strings.Join(f.notices, "\n")
	f.notices = nil
	return l
}

func TestNews(t *testing.T) {
	hook, tag := `"2.4"`, ""
	online := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !online:
			http.Error(w, "", 500)
		case r.URL.Path == "/mods.json":
			w.Write([]byte(`{"updated":"2026-12-27","mods":[{"id":"hook","name":"Hook","page":{"es":"https://modhangar.com/es/mods/hook/"},"version":` + hook + `},{"id":"jet","name":"Jet","version":"3.0"}]}`))
		case tag != "":
			w.Write([]byte(`[{"tag_name":"` + tag + `","assets":[{"name":"ModhangarManager.exe","browser_download_url":"https://github.com/x/y","size":5,"digest":"sha256:00"}]}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	oldC, oldG := core.CatalogURL, core.GitHubAPI
	core.CatalogURL, core.GitHubAPI = srv.URL+"/mods.json", srv.URL
	defer func() { core.CatalogURL, core.GitHubAPI = oldC, oldG }()

	root := t.TempDir()
	dir := filepath.Join(root, "data")
	c := core.Config{SavedDir: filepath.Join(root, "saved"), LibSaved: filepath.Join(root, "lib"), LibMain: filepath.Join(root, "libmain"), BackupDir: filepath.Join(root, "backups"), Lang: "es", Ready: true}
	for _, d := range []string{dir, c.SavedDir, filepath.Join(c.LibSaved, "Hook", "Mods"), filepath.Join(c.LibSaved, "Jet", "Mods")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range []string{"Hook", "Jet"} {
		os.WriteFile(filepath.Join(c.LibSaved, m, "Mods", m+".lua"), []byte("x"), 0o644)
	}
	h := &fakeHost{}
	a := NewApp(h, dir)
	if err := a.SetConfig(c); err != nil {
		t.Fatal(err)
	}
	has := func(mod, id, v string) {
		t.Helper()
		if err := a.eng.SetMeta(mod, func(m *core.Meta) { m.Catalog, m.Version = id, v }); err != nil {
			t.Fatal(err)
		}
	}
	want := func(what, notice string) {
		t.Helper()
		if got := h.take(); got != notice {
			t.Fatalf("%s:\n got %q\nwant %q", what, got, notice)
		}
	}
	has("Hook", "hook", "2.3")
	clicked := func(url string, shown int) {
		t.Helper()
		h.opened, h.shown = "", 0
		if a.NoticeClicked(); h.opened != url || h.shown != shown {
			t.Fatal(h.opened, h.shown)
		}
		h.shown = 0
	}
	has("Jet", "jet", "3.0")
	a.News(false)
	want("one", "Nueva versión de Hook | Ya está la 2.4. Tienes la 2.3. Pulsa para ver qué cambia.")
	a.News(false)
	want("once only", "")
	a.News(true)
	h.take()
	clicked("https://modhangar.com/es/mods/hook/?from=manager#versions", 0)
	a = NewApp(h, dir)
	a.News(false)
	want("nor after opening again", "")
	a.News(true)
	want("asked", "Nueva versión de Hook | Ya está la 2.4. Tienes la 2.3. Pulsa para ver qué cambia.")
	hook = `"2.5"`
	h.muted = true
	a.News(false)
	if h.shown != 0 {
		t.Fatal("the window must not come up on its own")
	}
	a.News(true)
	if h.shown != 1 {
		t.Fatal("asked with the notices off: the window is the answer")
	}
	h.muted = false
	has("Jet", "jet", "2.0")
	a.News(false)
	want("two, and the one that was muted", "2 mods con versión nueva | Hook, Jet. Pulsa para verlos.")
	clicked("", 1)
	tag = "v99.1"
	a.News(false)
	want("the program", "Nueva versión de Modhangar Manager | Ya está la 99.1. Tienes la "+appVersion+". Pulsa para actualizarla.")
	online = false
	if a.News(false) {
		t.Fatal("offline should be tried again soon")
	}
	want("offline, nobody asked", "")
	a.News(true)
	want("offline, asked", "No se ha podido mirar | Comprueba la conexión y vuelve a probar.")
	online, tag, hook = true, "", `"2.6"`
	c.NoNotices, c.AtLogin = true, true
	if err := a.SetConfig(c); err != nil {
		t.Fatal(err)
	}
	a.News(false)
	want("switched off", "")
	if len(h.login) != 1 || !h.login[0] {
		t.Fatal("login", h.login)
	}
	h.fail = os.ErrPermission
	c.AtLogin = false
	if a.SetConfig(c) == nil || !a.eng.Config().AtLogin {
		t.Fatal("a login setting Windows refuses must not look saved")
	}
	h.fail = nil
	a.trayHint()
	a.trayHint()
	if n := len(h.notices); n != 1 {
		t.Fatal("hint", n)
	}
}

func TestFits(t *testing.T) {
	if n := len(fits(strings.Repeat("ñ", 300), 64)); n != 63 {
		t.Fatal(n)
	}
	if u := fits(strings.Repeat("a", 61)+strings.Repeat("😀", 4), 64); u[len(u)-1] != '…' || u[len(u)-2] != 'a' {
		t.Fatal(u[len(u)-3:])
	}
	if s := list([]string{"a", "b", "c", "d", "e", "f"}); s != "a, b, c, d (+2)" {
		t.Fatal(s)
	}
}

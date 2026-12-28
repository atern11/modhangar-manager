package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestUpdateItself(t *testing.T) {
	w := newWorld(t)
	body, sum, tag, pre := "MZ new program", "", "v0.9.1", false
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/f" {
			rw.Write([]byte(body))
			return
		}
		fmt.Fprintf(rw, `[{"tag_name":%q,"prerelease":%v,"assets":[{"name":"otro.exe","digest":"sha256:0"},{"name":"ModhangarManager.exe","size":%d,"digest":%q,"browser_download_url":"%s/f"}]}]`, tag, pre, len(body), sum, srv.URL)
	}))
	defer srv.Close()
	defer func(a string) { GitHubAPI = a }(GitHubAPI)
	GitHubAPI, gitHubHosts["127.0.0.1"] = srv.URL, true
	set := func(b string) {
		s := sha256.Sum256([]byte(b))
		sum = "sha256:" + hex.EncodeToString(s[:])
	}
	set(body)
	none := func(now string) {
		t.Helper()
		if u, err := NewVersion(now); u != nil || err != nil {
			t.Fatal(u, err)
		}
	}
	none("0.9.1")
	none("0.10.0")
	pre = true
	none("0.9.0")
	pre = false
	good := sum
	sum = ""
	none("0.9.0")
	sum = good
	u, err := NewVersion("0.9.0")
	w.ok(err)
	if u == nil || u.Version != "0.9.1" || u.Page != AppRepo+"/releases/tag/v0.9.1" {
		t.Fatalf("%+v", u)
	}

	put(t, w.dir, "prog/Mi gestor.exe", "MZ old", old)
	exe := filepath.Join(w.dir, "prog", "Mi gestor.exe")
	p, err := w.FetchUpdate(context.Background(), u)
	w.ok(err)
	// Changed after it was checked: the program there stays.
	w.ok(os.WriteFile(p, []byte("MZ evil"), 0o644))
	w.code(SwapProgram(exe, p, u), "bad-update")
	w.is(tree(filepath.Dir(exe)), "Mi gestor.exe=MZ old")
	w.ok(os.WriteFile(p, []byte(body), 0o644))
	w.ok(SwapProgram(exe, p, u))
	w.is(tree(filepath.Dir(exe)), "Mi gestor.exe.old=MZ old\nMi gestor.exe=MZ new program")
	CleanUpdate(exe)
	w.is(tree(filepath.Dir(exe)), "Mi gestor.exe=MZ new program")

	// What arrives is not what GitHub says.
	body = "MZ other stuff"
	_, err = w.FetchUpdate(context.Background(), u)
	w.code(err, "bad-update")
}

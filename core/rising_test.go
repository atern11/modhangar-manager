package core

import (
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"
)

func TestRising(t *testing.T) {
	body := `{"patch":"2.9.34","mods":{},"up":["ef2000","f-35"]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(body)) }))
	defer srv.Close()
	defer func(u string) { SummaryURL = u }(SummaryURL)
	SummaryURL = srv.URL
	dir, at := t.TempDir(), time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	want := func(day int, ids ...string) {
		t.Helper()
		if got := LoadRising(dir, at.AddDate(0, 0, day)); !slices.Equal(got, ids) {
			t.Errorf("day %d: %v, not %v", day, got, ids)
		}
	}
	want(0)
	if err := FetchRising(dir, at); err != nil {
		t.Fatal(err)
	}
	want(0, "ef2000", "f-35")
	want(6, "ef2000", "f-35")
	want(7)
	body = "<html>"
	if err := FetchRising(dir, at); err != nil {
		t.Error("asked twice in a day: ", err)
	}
	if FetchRising(dir, at.AddDate(0, 0, 1)) == nil {
		t.Error("that was no list")
	}
	want(0, "ef2000", "f-35")
}

func TestFeaturedAreThere(t *testing.T) {
	b, err := os.ReadFile("../catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	c, err := ParseCatalog(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Featured) == 0 {
		t.Error("none")
	}
	for _, id := range c.Featured {
		if c.Get(id) == nil {
			t.Error(id)
		}
	}
}

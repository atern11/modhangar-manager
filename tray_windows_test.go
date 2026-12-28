package main

import (
	"os"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// Only on GitHub's machines: on a player's it would change whether the real program opens with Windows.
func TestAtLogin(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") == "" {
		t.Skip("changes the registry")
	}
	read := func() string {
		k, err := registry.OpenKey(registry.CURRENT_USER, loginKey, registry.QUERY_VALUE)
		if err != nil {
			return ""
		}
		defer k.Close()
		v, _, _ := k.GetStringValue(windowTitle)
		return v
	}
	for range 2 {
		if err := atLogin(`C:\a b\x.exe`, true); err != nil || read() != `"C:\a b\x.exe" --tray` {
			t.Fatal(err, read())
		}
	}
	for range 2 {
		if err := atLogin(`C:\a b\x.exe`, false); err != nil || read() != "" {
			t.Fatal(err, read())
		}
	}
}

func TestMuted(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") == "" {
		t.Skip("changes the registry")
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, noticeKey, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	defer k.DeleteValue("ToastEnabled")
	for v, want := range map[uint32]bool{0: true, 1: false} {
		if err := k.SetDWordValue("ToastEnabled", v); err != nil {
			t.Fatal(err)
		}
		if got := (&window{}).Muted(); got != want {
			t.Fatal(v, got)
		}
	}
}

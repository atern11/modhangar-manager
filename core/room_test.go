package core

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// It says which drive, how much is needed and how much there is, and leaves nothing behind, so it can be tried again.
func TestNoRoomSaysHowMuch(t *testing.T) {
	w := newWorld(t)
	file := zipOf(t, filepath.Join(w.dir, "dl", "Mod.zip"), "Mods/aircraft/X/entry.lua")
	free := uint64(50 << 20)
	roomOf = func(string) (uint64, bool) { return free, true }
	defer func() { roomOf = freeSpace }()
	_, err := w.Stage(file, "")
	if err == nil {
		t.Fatal("no error")
	}
	p := strings.Split(err.Error(), "|")
	if len(p) != 4 || p[0] != "no-room" || p[3] != "52428800" || len(p[2]) != 9 {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(w.c.LibSaved, "_*")); len(left) > 0 {
		t.Fatal(left)
	}
	free = 1 << 40
	s, err := w.Stage(file, "")
	w.ok(err)
	s.Drop()
}

func TestDiskFullHalfway(t *testing.T) {
	err := wrapIO(&os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC})
	if err == nil || !strings.HasPrefix(err.Error(), "disk-full|") {
		t.Fatal(err)
	}
}

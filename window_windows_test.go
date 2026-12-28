package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	win "golang.org/x/sys/windows"
)

// windowOf is the program's window in another process.
func windowOf(pid int) uintptr {
	t, _ := win.UTF16PtrFromString(windowTitle)
	for h := uintptr(0); ; {
		h, _, _ = findWindowEx.Call(0, h, 0, ptr(t))
		if h == 0 {
			return 0
		}
		var p uint32
		win.GetWindowThreadProcessId(win.HWND(h), &p)
		if int(p) == pid {
			return h
		}
	}
}

func soon(t *testing.T, what string, is func() bool) {
	t.Helper()
	for i := 0; i < 150; i++ {
		if is() {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("never happened: ", what)
}

// Two programs with different data folders have the same title. Opening one again, with a link or without, brings back that one.
func TestComesBack(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "manager.exe")
	if out, err := exec.Command("go", "build", "-tags", "desktop,production", "-ldflags", "-H windowsgui", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	shown := func(pid int) bool {
		v, _, _ := isWindowVisible.Call(windowOf(pid))
		return v != 0
	}
	start := func(data string, args ...string) *exec.Cmd {
		c := exec.Command(exe, args...)
		c.Env = append(os.Environ(), "MODHANGAR_MANAGER_DATA="+data)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		return c
	}
	var pids []int
	var datas []string
	for _, n := range []string{"one", "two"} {
		data := filepath.Join(dir, n)
		c := start(data)
		done := make(chan struct{})
		go func() { c.Wait(); close(done) }()
		t.Cleanup(func() {
			c.Process.Kill()
			<-done
			time.Sleep(2 * time.Second) // its browser lets go of the folder
			if b, _ := os.ReadFile(filepath.Join(data, "crash.txt")); len(b) > 0 {
				t.Errorf("crash: %s", b)
			}
		})
		pids, datas = append(pids, c.Process.Pid), append(datas, data)
		soon(t, "window "+n, func() bool { return shown(c.Process.Pid) })
	}
	time.Sleep(3 * time.Second)
	for round := 0; round < 6; round++ {
		for _, args := range [][]string{{"modhangar://hangar?h=sk-60"}, {}} {
			for i, pid := range pids {
				for _, p := range pids {
					if shown(p) {
						showWindow.Call(windowOf(p), 6) // minimised, which puts it away
					}
				}
				t.Log(round, args, i)
				soon(t, "both put away", func() bool { return !shown(pids[0]) && !shown(pids[1]) })
				if err := start(datas[i], args...).Wait(); err != nil {
					t.Fatal(err)
				}
				soon(t, "it comes back", func() bool { return shown(pid) })
				if small, _, _ := isIconic.Call(windowOf(pid)); small != 0 {
					t.Error("it is still minimised")
				}
				time.Sleep(time.Second)
				if shown(pids[1-i]) {
					t.Error("the other one came back")
				}
			}
		}
	}
}

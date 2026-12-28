package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The licences of other people's pieces ask to go with the program: a new one can't be forgotten.
func TestLicences(t *testing.T) {
	b, err := os.ReadFile("frontend/licences.txt")
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command("go", "list", "-tags", "desktop,production", "-deps", "-f", "{{with .Module}}{{.Path}} {{.Version}}{{end}}", ".")
	c.Env = append(os.Environ(), "GOOS=windows")
	out, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		m = strings.TrimSpace(m)
		if strings.Contains(m, " ") && !strings.Contains(string(b), "https://"+m) {
			t.Errorf("%s is missing: run scripts/licences.sh", m)
		}
	}
}

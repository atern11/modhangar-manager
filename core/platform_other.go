//go:build !windows

package core

import (
	"os"
	"path/filepath"
)

func busyErr(error) bool              { return false }
func dcsRunning() string              { return "" }
func freeSpace(string) (uint64, bool) { return 0, false }
func home() string                    { h, _ := os.UserHomeDir(); return h }
func savedGamesRoot() string          { return filepath.Join(home(), "Saved Games") }
func downloadsDir() string            { return filepath.Join(home(), "Downloads") }
func mainCandidates() []string        { return []string{filepath.Join(home(), "DCS World")} }
func ovgmeRoot() string               { return filepath.Join(home(), "OvGME") }

func markWeb(string) {}

func recycle(p string) error {
	return moveDir(p, filepath.Join(home(), ".trash", filepath.Base(p)+"-"+randomTag()))
}

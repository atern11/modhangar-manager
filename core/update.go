package core

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
)

// Where the versions of this program are published. Changed in tests.
var AppRepo = "https://github.com/atern11/modhangar-manager"

const appFile = "ModhangarManager.exe"

// Update is a version of this program newer than the one running.
type Update struct {
	Version string `json:"version"`
	Page    string `json:"page"` // what is new
	file    Asset
}

// NewVersion asks GitHub for a newer version of the program. nil when there is none.
func NewVersion(now string) (*Update, error) {
	r, err := LatestRelease(AppRepo, true, "")
	if err != nil {
		return nil, err
	}
	if d, ok := compareVersions(now, r.Version); !ok || d >= 0 || r.pre {
		return nil, nil
	}
	for _, a := range r.Assets {
		// Without GitHub's own fingerprint of the file there would be no way to check what arrives.
		if a.Name == appFile && strings.HasPrefix(a.digest, "sha256:") {
			return &Update{Version: r.Version, Page: AppRepo + "/releases/tag/" + r.tag, file: a}, nil
		}
	}
	return nil, nil
}

// FetchUpdate downloads it beside the library and checks it. The caller deletes its folder.
func (e *Engine) FetchUpdate(ctx context.Context, u *Update) (string, error) {
	p, err := e.Download(ctx, u.file)
	if err != nil {
		return "", err
	}
	if !isUpdate(p, u) {
		os.RemoveAll(filepath.Dir(p))
		return "", fail("bad-update")
	}
	return p, nil
}

func isUpdate(p string, u *Update) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	head := make([]byte, 2)
	f.Read(head)
	f.Close()
	return bytes.Equal(head, []byte("MZ")) && strings.EqualFold("sha256:"+fileSum(p), u.file.digest)
}

const oldProgram, newProgram = ".old", ".new"

// SwapProgram puts the new program in the place of the one running. Windows does not let it be deleted while it runs, but it
// does let it change its name. If anything fails, the one there was stays.
func SwapProgram(exe, fresh string, u *Update) error {
	if err := canWrite(filepath.Dir(exe)); err != nil {
		return fail("cant-write", filepath.Dir(exe))
	}
	next, old := exe+newProgram, exe+oldProgram
	defer os.Remove(next)
	if err := copyFile(fresh, next, nil); err != nil {
		return wrapIO(err)
	}
	if !isUpdate(next, u) {
		return fail("bad-update")
	}
	if err := removeFile(old); err != nil {
		return wrapIO(err)
	}
	if err := rename(exe, old); err != nil {
		return wrapIO(err)
	}
	if err := rename(next, exe); err != nil {
		if back := rename(old, exe); back != nil {
			return fail("update-half", old)
		}
		return wrapIO(err)
	}
	return nil
}

// CleanUpdate deletes the program of before, once the new one runs.
func CleanUpdate(exe string) {
	if exists(exe) {
		removeFile(exe + oldProgram)
		removeFile(exe + newProgram)
	}
}

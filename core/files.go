package core

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const tmpSuffix = ".mhtmp"

func osPath(root, rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func isDir(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() }

// same says whether a file on disk is still the one we recorded. Two seconds of slack: FAT and zip dates are that coarse.
func same(st fs.FileInfo, r FileRec) bool {
	if st == nil || st.Size() != r.Size {
		return false
	}
	d := st.ModTime().Unix() - r.MTime
	return d >= -2 && d <= 2
}

func stat(p string) fs.FileInfo {
	st, err := os.Lstat(p)
	if err != nil {
		return nil
	}
	return st
}

// copyFile writes dst completely or not at all, and keeps the date.
func copyFile(src, dst string, onBytes func(int64)) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + tmpSuffix
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = io.CopyBuffer(struct{ io.Writer }{&counter{out, onBytes}}, struct{ io.Reader }{in}, make([]byte, 1<<20))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chtimes(tmp, time.Now(), st.ModTime())
	}
	if err == nil {
		err = replace(tmp, dst)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// patient tries again for a moment when Windows says a file is busy. Antivirus and search indexing open every file
// that has just been written, for a few thousandths of a second, and without this a whole job would fail for it.
func patient(do func() error) error {
	err := do()
	for wait := 10 * time.Millisecond; err != nil && busyErr(err) && wait < time.Second; wait *= 2 {
		time.Sleep(wait)
		err = do()
	}
	return err
}

func rename(src, dst string) error { return patient(func() error { return os.Rename(src, dst) }) }

// replace renames over dst even when dst is marked read-only.
func replace(src, dst string) error {
	if st, e := os.Lstat(dst); e == nil && st.Mode().Perm()&0o200 == 0 {
		os.Chmod(dst, 0o666)
	}
	return rename(src, dst)
}

func removeFile(p string) error {
	if st, e := os.Lstat(p); e == nil && st.Mode().Perm()&0o200 == 0 {
		os.Chmod(p, 0o666)
	}
	err := patient(func() error { return os.Remove(p) })
	if notExist(err) {
		return nil
	}
	return err
}

// removeEmptyDir deletes a folder only when nothing is left in it. Some other programs drop an empty .tmp beside a file
// that is being deleted and take it away at once: that is worth a short wait, but it is never ours to delete.
func removeEmptyDir(p string, until time.Time) bool {
	for {
		err := os.Remove(p)
		if err == nil || notExist(err) {
			return true
		}
		list, e := os.ReadDir(p)
		if e != nil {
			return false
		}
		for _, d := range list {
			st, err := d.Info()
			if err == nil && (d.IsDir() || st.Size() > 0 || !strings.EqualFold(filepath.Ext(d.Name()), ".tmp")) {
				return false
			}
		}
		if time.Now().After(until) {
			return false
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// moveFile renames, or copies and deletes when the two are on different drives.
func moveFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if sameVolume(src, dst) && replace(src, dst) == nil {
		return nil
	}
	if err := copyFile(src, dst, nil); err != nil {
		return err
	}
	return removeFile(src)
}

func moveDir(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if sameVolume(src, dst) && rename(src, dst) == nil {
		return nil
	}
	if err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return copyFile(p, filepath.Join(dst, rel), nil)
	}); err != nil {
		return err
	}
	return os.RemoveAll(src)
}

type counter struct {
	w  io.Writer
	fn func(int64)
}

func (c *counter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if c.fn != nil {
		c.fn(int64(n))
	}
	return n, err
}

// Loose files at the top of a mod (read-me, pictures, its author's installers) are for the player, not for DCS.
var looseDocs = map[string]bool{
	".txt": true, ".md": true, ".pdf": true, ".doc": true, ".docx": true, ".rtf": true, ".odt": true, ".html": true, ".htm": true, ".url": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": true, ".bat": true, ".cmd": true, ".ps1": true,
	".zip": true, ".7z": true, ".rar": true, ".ini": true, ".db": true, ".ds_store": true, ".gitignore": true, ".gitattributes": true,
}

// modFiles lists what a mod of the library puts in DCS, ordered by path.
func modFiles(root string) ([]FileRec, error) {
	var out []FileRec
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && strings.EqualFold(d.Name(), ".git") {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !strings.Contains(rel, "/") && (looseDocs[strings.ToLower(filepath.Ext(rel))] || strings.EqualFold(rel, "license")) {
			return nil
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		out = append(out, FileRec{Path: rel, Size: st.Size(), MTime: st.ModTime().Unix()})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return keyOf(out[i].Path) < keyOf(out[j].Path) })
	return out, err
}

func dirSize(root string) (n int64) {
	filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if st, e := d.Info(); e == nil {
				n += st.Size()
			}
		}
		return nil
	})
	return
}

func sameVolume(a, b string) bool {
	va, vb := filepath.VolumeName(a), filepath.VolumeName(b)
	return strings.EqualFold(va, vb)
}

// inside says whether p is root or hangs from it.
func inside(root, p string) bool {
	if root == "" || p == "" {
		return false
	}
	r, err := filepath.Rel(strings.ToLower(filepath.Clean(root)), strings.ToLower(filepath.Clean(p)))
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

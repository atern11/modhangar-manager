package core

import (
	"archive/zip"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bodgit/sevenzip"
	"github.com/nwaples/rardecode/v2"
	"golang.org/x/text/encoding/charmap"
)

// safeRel cleans a path that comes inside an archive. Anything that points outside its folder is refused.
func safeRel(name string) (string, error) {
	n := strings.ReplaceAll(name, `\`, "/")
	if strings.ContainsRune(n, 0) || strings.HasPrefix(n, "/") || strings.Contains(n, ":") {
		return "", fail("bad-archive", name)
	}
	for _, p := range strings.Split(n, "/") {
		if p == ".." {
			return "", fail("bad-archive", name)
		}
	}
	n = path.Clean(n)
	if n == "." {
		return "", nil
	}
	return n, nil
}

type unpacker struct {
	dir   string
	done  int64
	total int64
	files int
	prog  func(float64)
}

func (u *unpacker) put(name string, isDir, regular bool, size int64, mod time.Time, open func() (io.ReadCloser, error)) error {
	rel, err := safeRel(name)
	if err != nil {
		return err
	}
	if rel == "" || (!isDir && !regular) {
		return nil
	}
	dst := osPath(u.dir, rel)
	if isDir {
		return os.MkdirAll(dst, 0o755)
	}
	if u.files++; u.files > 200000 {
		return fail("bad-archive", "too many files")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	r, err := open()
	if err != nil {
		return err
	}
	defer r.Close()
	w, err := os.Create(dst)
	if err != nil {
		return err
	}
	// Never write more than the archive said the file takes: that is how a zip bomb works.
	n, err := io.CopyBuffer(struct{ io.Writer }{&counter{w, func(n int64) {
		u.done += n
		if u.total > 0 && u.prog != nil {
			u.prog(float64(u.done) / float64(u.total))
		}
	}}}, struct{ io.Reader }{io.LimitReader(r, size+1)}, make([]byte, 1<<20))
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > size {
		err = fail("bad-archive", name)
	}
	if err == nil && mod.Year() > 1980 {
		os.Chtimes(dst, mod, mod)
	}
	return err
}

func (u *unpacker) room(total int64) error {
	u.total = total
	if err := needRoom(u.dir, total); err != nil {
		return err
	}
	return nil
}

// Unpack extracts a zip, 7z or rar into dir.
func Unpack(file, dir string, prog func(float64)) error {
	u := &unpacker{dir: dir, prog: prog}
	var err error
	switch strings.ToLower(filepath.Ext(file)) {
	case ".zip", ".ozp": // OvGME's packages are zips
		err = u.zip(file)
	case ".7z":
		err = u.seven(file)
	case ".rar":
		err = u.rar(file)
	default:
		return fail("not-archive", filepath.Base(file))
	}
	var known *Err
	var pe *fs.PathError
	if err != nil && !errors.As(err, &known) {
		if errors.As(err, &pe) {
			return wrapIO(err)
		}
		return fail("broken-archive", filepath.Base(file)+": "+err.Error())
	}
	return err
}

func (u *unpacker) zip(file string) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	var total int64
	for _, f := range z.File {
		if f.Flags&1 != 0 {
			return fail("needs-password", filepath.Base(file))
		}
		total += int64(f.UncompressedSize64)
	}
	if err := u.room(total); err != nil {
		return err
	}
	for _, f := range z.File {
		// Zips made by old tools, or by 7-Zip, keep the names in the code page of DOS, not in UTF-8.
		if f.NonUTF8 && !utf8.ValidString(f.Name) {
			if s, err := charmap.CodePage850.NewDecoder().String(f.Name); err == nil {
				f.Name = s
			}
		}
		dir := f.FileInfo().IsDir() || strings.HasSuffix(f.Name, `\`)
		if err := u.put(f.Name, dir, f.Mode().IsRegular(), int64(f.UncompressedSize64), f.Modified, f.Open); err != nil {
			return err
		}
	}
	return nil
}

func (u *unpacker) seven(file string) error {
	z, err := sevenzip.OpenReader(file)
	if err != nil {
		var re *sevenzip.ReadError
		if errors.As(err, &re) && re.Encrypted {
			return fail("needs-password", filepath.Base(file))
		}
		return err
	}
	defer z.Close()
	var total int64
	for _, f := range z.File {
		total += int64(f.UncompressedSize)
	}
	if err := u.room(total); err != nil {
		return err
	}
	for _, f := range z.File {
		if err := u.put(f.Name, f.FileInfo().IsDir(), f.Mode().IsRegular(), int64(f.UncompressedSize), f.Modified, f.Open); err != nil {
			var re *sevenzip.ReadError
			if errors.As(err, &re) && re.Encrypted {
				return fail("needs-password", filepath.Base(file))
			}
			return err
		}
	}
	return nil
}

func (u *unpacker) rar(file string) error {
	list, err := rardecode.List(file)
	if err != nil {
		if errors.Is(err, rardecode.ErrArchiveEncrypted) || errors.Is(err, rardecode.ErrArchivedFileEncrypted) {
			return fail("needs-password", filepath.Base(file))
		}
		return err
	}
	var total int64
	for _, f := range list {
		if f.Encrypted {
			return fail("needs-password", filepath.Base(file))
		}
		total += f.UnPackedSize
	}
	if err := u.room(total); err != nil {
		return err
	}
	// Read in order: in a «solid» rar, jumping to one file means unpacking all the ones before it.
	z, err := rardecode.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	for {
		h, err := z.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		size := h.UnPackedSize
		if h.UnKnownSize {
			size = 1 << 40
		}
		if err := u.put(h.Name, h.IsDir, h.Mode().IsRegular(), size, h.ModificationTime, func() (io.ReadCloser, error) { return io.NopCloser(z), nil }); err != nil {
			return err
		}
	}
}

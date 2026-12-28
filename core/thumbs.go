package core

import (
	"archive/zip"
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image/jpeg"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Picture is one texture of a skin, ready for the window.
type Picture struct {
	Name string `json:"name"`
	Data string `json:"data"` // a data: URL
}

const thumbSide = 192

var (
	textureRe  = regexp.MustCompile(`\{\s*(?:"([^"\n]*)"|'([^'\n]*)'|\[\[([^\]\n]*)\]\])\s*,\s*(\w+)\s*,\s*(?:"([^"\n]*)"|'([^'\n]*)'|\[\[([^\]\n]*)\]\])`)
	pictureExt = map[string]bool{".dds": true, ".tga": true, ".bmp": true, ".png": true, ".jpg": true, ".jpeg": true}
	skinGood   = regexp.MustCompile(`fus|body|hull|main|airframe|exterior|korpus|planer`)
	skinFair   = regexp.MustCompile(`top|wing|front|nose|ext|_0?1\b|tail|krylo`)
	skinBad    = regexp.MustCompile(`pilot|helmet|pylon|pilon|tank|ptb|empty|numb|bort|decal|nrm|norm|rough|spec|glass|gear|wheel|cockpit|cpt|suit|rail|rack|missile|lod|canopy|patch|visor|seat|bn\b|tcs|engine|nozzle|damage|flap|stick`)
)

// diffuse lists the colour textures a description.lua names, the ones that best show the skin first.
func diffuse(lua []byte) (out []string) {
	lua = luaComment.ReplaceAll(bytes.ReplaceAll(lua, []byte("\r"), nil), nil)
	type cand struct {
		tex   string
		score int
	}
	var list []cand
	seen := map[string]bool{}
	for _, m := range textureRe.FindAllSubmatch(lua, -1) {
		if k := strings.ToLower(string(m[4])); k != "0" && k != "diffuse" {
			continue
		}
		tex := slashed(firstGroup(m[4:]))
		if tex == "" || seen[tex] {
			continue
		}
		seen[tex] = true
		list = append(list, cand{tex, looks(path.Base(tex)) + looks(strings.ToLower(firstGroup(m[:4])))/2})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].score > list[j].score })
	for _, c := range list {
		out = append(out, c.tex)
	}
	return
}

func looks(n string) (s int) {
	if skinGood.MatchString(n) {
		s += 6
	}
	if skinFair.MatchString(n) {
		s += 2
	}
	if skinBad.MatchString(n) {
		s -= 10
	}
	return
}

// texture is a picture file, loose or inside a zip.
type texture struct {
	file  string
	entry string // inside the zip
	size  int64
}

func (x texture) open() (io.ReadCloser, error) {
	if x.entry == "" {
		return os.Open(x.file)
	}
	z, err := zip.OpenReader(x.file)
	if err != nil {
		return nil, err
	}
	for _, f := range z.File {
		if f.Name == x.entry {
			r, err := f.Open()
			if err != nil {
				break
			}
			return struct {
				io.Reader
				io.Closer
			}{r, z}, nil
		}
	}
	z.Close()
	return nil, errPicture
}

func stem(n string) string {
	n = strings.ToLower(path.Base(strings.ReplaceAll(n, `\`, "/")))
	if pictureExt[path.Ext(n)] {
		n = strings.TrimSuffix(n, path.Ext(n))
	}
	return n
}

// texturesIn lists the pictures of a folder, with its subfolders and the zips it has, or of a zip, by name without extension.
func texturesIn(p string, deep bool) map[string]texture {
	out := map[string]texture{}
	add := func(name string, t texture) {
		if k := stem(name); pictureExt[strings.ToLower(path.Ext(strings.ReplaceAll(name, `\`, "/")))] {
			// A .dds is what DCS takes first.
			if have, ok := out[k]; !ok || (!strings.HasSuffix(strings.ToLower(have.file+have.entry), ".dds") && strings.HasSuffix(strings.ToLower(name), ".dds")) {
				out[k] = t
			}
		}
	}
	zipped := func(p string) {
		if z, err := zip.OpenReader(p); err == nil {
			defer z.Close()
			for _, f := range z.File {
				add(f.Name, texture{p, f.Name, int64(f.UncompressedSize64)})
			}
		}
	}
	if strings.EqualFold(filepath.Ext(p), ".zip") && !isDir(p) {
		zipped(p)
		return out
	}
	n := 0
	filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if n++; n > 5000 {
			return filepath.SkipAll
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		if deep && strings.EqualFold(filepath.Ext(q), ".zip") {
			zipped(q)
		} else if st, err := d.Info(); err == nil {
			add(d.Name(), texture{q, "", st.Size()})
		}
		return nil
	})
	return out
}

// skinTextures finds up to n textures of a skin, best first.
func (e *Engine) skinTextures(id string, n int) (out []texture, names []string) {
	at := e.SkinFolder(id)
	if at == "" {
		return
	}
	parts := strings.SplitN(id, "|", 3)
	c := e.Config()
	root := c.SavedDir
	if parts[0] != "" {
		root = filepath.Join(c.Lib(Target(parts[1])), parts[0])
	}
	own := texturesIn(at, false)
	var lua []byte
	if isDir(at) {
		if f := findFold(at, "description.lua"); exists(f) {
			if r, err := os.Open(f); err == nil {
				lua, _ = io.ReadAll(io.LimitReader(r, 1<<20))
				r.Close()
			}
		}
	} else if z, err := zip.OpenReader(at); err == nil {
		for _, f := range z.File {
			if strings.EqualFold(path.Base(strings.ReplaceAll(f.Name, `\`, "/")), "description.lua") {
				if r, err := f.Open(); err == nil {
					lua, _ = io.ReadAll(io.LimitReader(r, 1<<20))
					r.Close()
				}
				break
			}
		}
		z.Close()
	}
	read := map[string]map[string]texture{}
	in := func(p string, deep bool) map[string]texture {
		if read[p] == nil {
			read[p] = texturesIn(p, deep)
		}
		return read[p]
	}
	rel := slashed(parts[2])
	// Packs may keep what their skins share in a folder called Textures, beside Liveries.
	shared := ""
	if i := strings.LastIndex("/"+rel, "/liveries/"); i >= 0 {
		shared = findFold(osPath(root, parts[2][:max(0, i-1)]), "Textures")
	}
	used := map[texture]bool{}
	take := func(name string, t texture) {
		if !used[t] && len(out) < n && t.size < 400<<20 {
			used[t] = true
			out = append(out, t)
			names = append(names, path.Base(name))
		}
	}
	for _, tex := range diffuse(lua) {
		if len(out) >= n {
			break
		}
		if t, ok := own[stem(tex)]; ok && !strings.Contains(tex, "..") {
			take(tex, t)
			continue
		}
		if strings.HasPrefix(tex, "../") {
			dir := path.Clean(path.Join(rel, path.Dir(tex)))
			if p, err := safeRel(dir); err == nil && p != "" && strings.Contains("/"+p+"/", "/liveries/") {
				for _, cand := range []string{under(root, p), under(root, p+".zip")} {
					if exists(cand) {
						if t, ok := in(cand, false)[stem(tex)]; ok {
							take(tex, t)
							break
						}
					}
				}
			}
			continue
		}
		if parts[0] != "" && shared != "" && exists(shared) {
			if t, ok := in(shared, true)[stem(tex)]; ok {
				take(tex, t)
			}
		}
	}
	if len(out) == 0 {
		// It names none we can find: its biggest picture that looks like paint.
		var keys []string
		for k := range own {
			if !strings.Contains(k, "rough") && !strings.HasSuffix(k, "_nrm") && !strings.HasSuffix(k, "_normal") {
				keys = append(keys, k)
			}
		}
		sort.Slice(keys, func(i, j int) bool {
			if a, b := own[keys[i]].size, own[keys[j]].size; a != b {
				return a > b
			}
			return keys[i] < keys[j]
		})
		for _, k := range keys {
			take(k, own[k])
		}
	}
	return
}

// under is osPath for a path whose capitals we don't know.
func under(root, rel string) string {
	for _, p := range strings.Split(rel, "/") {
		root = findFold(root, p)
	}
	return root
}

func picture(t texture, px int) ([]byte, error) {
	r, err := t.open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	ext := strings.ToLower(filepath.Ext(t.file))
	if t.entry != "" {
		ext = strings.ToLower(path.Ext(t.entry))
	}
	m, err := readPicture(r, ext, px)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, shrink(m, px), &jpeg.Options{Quality: 82}); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func dataURL(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b)
}

// Two at a time: a texture unpacked takes a good piece of memory.
var drawing = make(chan struct{}, 2)

// guard keeps a broken picture from taking the program with it.
func guard(err *error) {
	if x := recover(); x != nil {
		*err = fmt.Errorf("picture: %v", x)
	}
}

// SkinThumb is the little picture of a skin, or "" when there is none. It is kept on disk until the skin changes.
func (e *Engine) SkinThumb(id string) (url string, err error) {
	defer guard(&err)
	at := e.SkinFolder(id)
	if at == "" {
		return "", nil
	}
	key := "2|" + strings.ToLower(at)
	for _, p := range []string{at, findFold(at, "description.lua")} {
		if st := stat(p); st != nil {
			key += fmt.Sprint("|", st.Size(), "|", st.ModTime().Unix())
		} else if st, err := os.Stat(p); err == nil {
			key += fmt.Sprint("|", st.ModTime().Unix())
		}
	}
	sum := sha1.Sum([]byte(key))
	keep := filepath.Join(e.dir, "thumbs", hex.EncodeToString(sum[:])+".jpg")
	if b, err := os.ReadFile(keep); err == nil {
		return dataURL(b), nil
	}
	drawing <- struct{}{}
	defer func() { <-drawing }()
	var b []byte
	list, _ := e.skinTextures(id, 4)
	for _, t := range list {
		if b, err = picture(t, thumbSide); err == nil {
			break
		}
	}
	if os.MkdirAll(filepath.Dir(keep), 0o755) == nil {
		tmp := keep + "." + randomTag()
		if os.WriteFile(tmp, b, 0o644) != nil || os.Rename(tmp, keep) != nil {
			os.Remove(tmp)
		}
	}
	return dataURL(b), nil
}

// SkinPictures gives some of the textures of a skin, bigger.
func (e *Engine) SkinPictures(id string) (out []Picture, err error) {
	defer guard(&err)
	out = []Picture{}
	drawing <- struct{}{}
	defer func() { <-drawing }()
	list, names := e.skinTextures(id, 8)
	for i, t := range list {
		if len(out) == 6 {
			break
		}
		if b, err := picture(t, 900); err == nil {
			out = append(out, Picture{names[i], dataURL(b)})
		}
	}
	return out, nil
}

package core

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math/bits"

	"github.com/woozymasta/bcn"
	"golang.org/x/image/bmp"
)

var errPicture = errors.New("not a picture we read")

const maxSide = 16384

// readPicture decodes a texture no bigger than it has to be: at least px on its longer side, if the file has that much.
// Transparency is ignored, since DCS uses it for other things.
func readPicture(r io.Reader, ext string, px int) (image.Image, error) {
	br := bufio.NewReaderSize(r, 256<<10)
	switch ext {
	case ".dds":
		return readDDS(br, px)
	case ".tga":
		return readTGA(br, px)
	case ".bmp":
		if err := checkSize(br, func(b []byte) (int, int) {
			return int(int32(binary.LittleEndian.Uint32(b[18:]))), abs(int(int32(binary.LittleEndian.Uint32(b[22:]))))
		}, 26); err != nil {
			return nil, err
		}
		return bmp.Decode(br)
	case ".png", ".jpg", ".jpeg":
		head, _ := br.Peek(256 << 10)
		c, _, err := image.DecodeConfig(bytes.NewReader(head))
		if err != nil {
			return nil, err
		}
		if c.Width > maxSide || c.Height > maxSide || c.Width*c.Height > 70e6 {
			return nil, errPicture
		}
		m, _, err := image.Decode(br)
		return m, err
	}
	return nil, errPicture
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func checkSize(br *bufio.Reader, dims func([]byte) (int, int), n int) error {
	b, err := br.Peek(n)
	if err != nil {
		return err
	}
	if w, h := dims(b); w < 1 || h < 1 || w > maxSide || h > maxSide || w*h > 70e6 {
		return errPicture
	}
	return nil
}

type mask struct {
	shift, size int
	bits        uint32
}

func newMask(m uint32) mask { return mask{bits.TrailingZeros32(m), bits.OnesCount32(m), m} }
func (m mask) of(v uint32) uint8 {
	if m.bits == 0 {
		return 0
	}
	x := (v & m.bits) >> m.shift
	if m.size >= 8 {
		return uint8(x >> (m.size - 8))
	}
	return uint8(x * 255 / (1<<m.size - 1))
}

func readDDS(r io.Reader, px int) (image.Image, error) {
	var h [128]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	if string(h[:4]) != "DDS " {
		return nil, errPicture
	}
	u := func(i int) uint32 { return binary.LittleEndian.Uint32(h[i:]) }
	ht, wd, mips := int(u(12)), int(u(16)), int(u(28))
	if wd < 1 || ht < 1 || wd > maxSide || ht > maxSide {
		return nil, errPicture
	}
	block, bpp := 0, 0
	var decode func([]byte, int, int) ([]byte, error)
	var ms [3]mask
	gray := false
	four := string(h[84:88])
	if u(80)&4 == 0 {
		bpp = int(u(88)) / 8
		ms = [3]mask{newMask(u(92)), newMask(u(96)), newMask(u(100))}
		gray = ms[1].bits == 0 && ms[2].bits == 0
		if gray && ms[0].bits == 0 {
			return nil, errPicture
		}
	} else if four == "DX10" {
		var x [20]byte
		if _, err := io.ReadFull(r, x[:]); err != nil {
			return nil, err
		}
		switch binary.LittleEndian.Uint32(x[:]) {
		case 70, 71, 72:
			four = "DXT1"
		case 73, 74, 75:
			four = "DXT3"
		case 76, 77, 78:
			four = "DXT5"
		case 79, 80:
			four = "ATI1"
		case 97, 98, 99:
			block, decode = 16, bcn.DecodeBC7
		case 27, 28, 29:
			bpp, ms = 4, [3]mask{newMask(0xff), newMask(0xff00), newMask(0xff0000)}
		case 87, 88, 90, 91, 93:
			bpp, ms = 4, [3]mask{newMask(0xff0000), newMask(0xff00), newMask(0xff)}
		default:
			return nil, errPicture
		}
	}
	switch four {
	case "DXT1":
		block, decode = 8, bcn.DecodeBC1
	case "DXT2", "DXT3":
		block, decode = 16, bcn.DecodeBC2
	case "DXT4", "DXT5":
		block, decode = 16, bcn.DecodeBC3
	case "ATI1", "BC4U":
		block, decode, gray = 8, bcn.DecodeBC4, true
	}
	if block == 0 && (bpp < 1 || bpp > 4) {
		return nil, errPicture
	}
	// The smallest copy that is big enough: the file has them from the biggest down.
	for n := 1; n < mips && max(wd, ht)/2 >= px; n++ {
		size := int64(wd) * int64(ht) * int64(bpp)
		if block > 0 {
			size = int64((wd+3)/4) * int64((ht+3)/4) * int64(block)
		}
		if _, err := io.CopyN(io.Discard, r, size); err != nil {
			return nil, err
		}
		wd, ht = max(1, wd/2), max(1, ht/2)
	}
	if block == 0 {
		step := max(1, max(wd, ht)/(px*2))
		out := image.NewNRGBA(image.Rect(0, 0, (wd+step-1)/step, (ht+step-1)/step))
		row := make([]byte, wd*bpp)
		for y := 0; y < ht; y++ {
			if _, err := io.ReadFull(r, row); err != nil {
				return nil, err
			}
			if y%step != 0 {
				continue
			}
			for x := 0; x < wd; x += step {
				var v uint32
				for i := bpp - 1; i >= 0; i-- {
					v = v<<8 | uint32(row[x*bpp+i])
				}
				c := color.NRGBA{ms[0].of(v), ms[1].of(v), ms[2].of(v), 255}
				if gray {
					c.G, c.B = c.R, c.R
				}
				out.SetNRGBA(x/step, y/step, c)
			}
		}
		return out, nil
	}
	// Without smaller copies, one block of every few is enough.
	bw, bh := (wd+3)/4, (ht+3)/4
	step := max(1, max(wd, ht)/(px*4))
	ow, oh := (bw+step-1)/step, (bh+step-1)/step
	data := make([]byte, 0, ow*oh*block)
	row := make([]byte, bw*block)
	for y := 0; y < bh; y++ {
		if _, err := io.ReadFull(r, row); err != nil {
			return nil, err
		}
		if y%step == 0 {
			for x := 0; x < bw; x += step {
				data = append(data, row[x*block:(x+1)*block]...)
			}
		}
	}
	pix, err := decode(data, ow*4, oh*4)
	if err != nil {
		return nil, err
	}
	if len(pix) < ow*oh*64 {
		return nil, errPicture
	}
	for i := 0; i < len(pix); i += 4 {
		if gray {
			pix[i+1], pix[i+2] = pix[i], pix[i]
		}
		pix[i+3] = 255
	}
	m := &image.NRGBA{Pix: pix, Stride: ow * 16, Rect: image.Rect(0, 0, ow*4, oh*4)}
	if step == 1 {
		// Without the padding of the last blocks.
		return m.SubImage(image.Rect(0, 0, wd, ht)), nil
	}
	return m, nil
}

func readTGA(r *bufio.Reader, px int) (image.Image, error) {
	var h [18]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	kind, wd, ht, bpp := h[2], int(binary.LittleEndian.Uint16(h[12:])), int(binary.LittleEndian.Uint16(h[14:])), int(h[16])/8
	if wd < 1 || ht < 1 || wd > maxSide || ht > maxSide || h[1] != 0 {
		return nil, errPicture
	}
	switch {
	case (kind == 2 || kind == 10) && (bpp == 3 || bpp == 4):
	case (kind == 3 || kind == 11) && bpp == 1:
	default:
		return nil, errPicture
	}
	if _, err := io.CopyN(io.Discard, r, int64(h[0])); err != nil {
		return nil, err
	}
	step := max(1, max(wd, ht)/(px*2))
	out := image.NewNRGBA(image.Rect(0, 0, (wd+step-1)/step, (ht+step-1)/step))
	row := make([]byte, wd*bpp)
	var one [4]byte
	left, repeat := 0, false
	for y := 0; y < ht; y++ {
		if kind < 8 {
			if _, err := io.ReadFull(r, row); err != nil {
				return nil, err
			}
		} else {
			for x := 0; x < wd; x++ {
				if left == 0 {
					b, err := r.ReadByte()
					if err != nil {
						return nil, err
					}
					left, repeat = int(b&127)+1, b&128 != 0
					if repeat {
						if _, err := io.ReadFull(r, one[:bpp]); err != nil {
							return nil, err
						}
					}
				}
				if repeat {
					copy(row[x*bpp:], one[:bpp])
				} else if _, err := io.ReadFull(r, row[x*bpp:(x+1)*bpp]); err != nil {
					return nil, err
				}
				left--
			}
		}
		at := y
		if h[17]&0x20 == 0 {
			at = ht - 1 - y // from the bottom up
		}
		if at%step != 0 {
			continue
		}
		for x := 0; x < wd; x += step {
			p := row[x*bpp:]
			c := color.NRGBA{p[0], p[0], p[0], 255}
			if bpp > 1 {
				c.R, c.G = p[2], p[1]
			}
			out.SetNRGBA(x/step, at/step, c)
		}
	}
	return out, nil
}

// shrink averages a picture down until its longer side is px at most.
func shrink(m image.Image, px int) *image.NRGBA {
	b := m.Bounds()
	w, h := b.Dx(), b.Dy()
	ow, oh := w, h
	if s := max(w, h); s > px {
		ow, oh = max(1, w*px/s), max(1, h*px/s)
	}
	out := image.NewNRGBA(image.Rect(0, 0, ow, oh))
	src, fast := m.(*image.NRGBA)
	for y := 0; y < oh; y++ {
		y0, y1 := y*h/oh, max((y+1)*h/oh, y*h/oh+1)
		for x := 0; x < ow; x++ {
			x0, x1 := x*w/ow, max((x+1)*w/ow, x*w/ow+1)
			var r, g, bl, n uint32
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					if fast {
						i := src.PixOffset(b.Min.X+sx, b.Min.Y+sy)
						r, g, bl = r+uint32(src.Pix[i]), g+uint32(src.Pix[i+1]), bl+uint32(src.Pix[i+2])
					} else {
						c := color.NRGBAModel.Convert(m.At(b.Min.X+sx, b.Min.Y+sy)).(color.NRGBA)
						r, g, bl = r+uint32(c.R), g+uint32(c.G), bl+uint32(c.B)
					}
					n++
				}
			}
			i := out.PixOffset(x, y)
			out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = uint8(r/n), uint8(g/n), uint8(bl/n), 255
		}
	}
	return out
}

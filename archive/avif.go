package archive

import (
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
)

// AVIF pages go to the reader as they are: an iPad, a Mac and a browser show
// them. LCS decodes one only to make a cover or a thumbnail from it, or to learn
// its size, with libavif and dav1d compiled to WebAssembly and run by wazero,
// like PDFium (see pdf.go). Importing this package lets image.Decode read AVIF.
//
// avif/avif.wasm.gz is lib/avif.wasm.gz of github.com/gen2brain/avif v0.6.0,
// unchanged. That package isn't imported because it would load any libavif it
// finds on the computer, and because on a Mac it runs machine code without
// asking whether it may, which ends the server (pdfJITAllowed). Licenses:
// LICENSE-avif.txt.

//go:embed avif/avif.wasm.gz
var avifWasm []byte

var errAVIF = errors.New("can't read this AVIF picture")

var avifDecoder = newWasmDecoder("avif", avifWasm)

// readAVIF returns the size of the AVIF picture in data, and the picture itself
// unless sizeOnly.
//
// ponytail: a picture stored turned (irot, imir) isn't turned back. Scanners
// don't store pages that way; if they start to, covers of those lie on a side.
func readAVIF(data []byte, sizeOnly bool) (img image.Image, cfg image.Config, err error) {
	if len(data) == 0 {
		return nil, cfg, errAVIF
	}
	m, err := avifDecoder.start()
	if err != nil {
		return nil, cfg, err
	}
	defer m.close()
	mem := m.mem

	alloc := func(n uint64) (uint32, error) { return m.alloc(n, errAVIF) }
	in, err := alloc(uint64(len(data)))
	if err != nil {
		return nil, cfg, err
	}
	facts, err := alloc(6 * 4) // width, height, depth, pictures; how long it shows (a float64)
	if err != nil {
		return nil, cfg, err
	}
	shown := facts + 16
	// decode says all is well also when it couldn't draw the picture. It sets
	// this only when it could.
	if !mem.Write(in, data) || !mem.WriteFloat64Le(shown, math.Inf(-1)) {
		return nil, cfg, errAVIF
	}
	decode := func(sizeOnly, out uint32) error {
		r, err := m.decode(uint64(in), uint64(len(data)), uint64(sizeOnly), 0,
			uint64(facts), uint64(facts+4), uint64(facts+8), uint64(facts+12), uint64(shown), uint64(out))
		if err != nil {
			return fmt.Errorf("%w: %v", errAVIF, err)
		}
		if uint32(r[0]) == 0 {
			return errAVIF
		}
		return nil
	}
	if err := decode(1, 0); err != nil {
		return nil, cfg, err
	}
	w, _ := mem.ReadUint32Le(facts)
	h, _ := mem.ReadUint32Le(facts + 4)
	depth, _ := mem.ReadUint32Le(facts + 8)
	if w == 0 || h == 0 || w > 1<<16 || h > 1<<16 {
		return nil, cfg, errAVIF
	}
	deep := depth > 8
	cfg = image.Config{ColorModel: color.RGBAModel, Width: int(w), Height: int(h)}
	perPixel := uint64(4)
	if deep {
		cfg.ColorModel = color.RGBA64Model
		perPixel = 8
	}
	if sizeOnly {
		return nil, cfg, nil
	}

	size := uint64(w) * uint64(h) * perPixel
	out, err := alloc(size)
	if err != nil {
		return nil, cfg, err
	}
	if err := decode(0, out); err != nil {
		return nil, cfg, err
	}
	if s, _ := mem.ReadFloat64Le(shown); math.IsInf(s, -1) {
		return nil, cfg, fmt.Errorf("%w: damaged", errAVIF)
	}
	px, ok := mem.Read(out, uint32(size))
	if !ok {
		return nil, cfg, errAVIF
	}
	bounds := image.Rect(0, 0, int(w), int(h))
	if deep {
		img := image.NewRGBA64(bounds)
		for i := 0; i < len(px); i += 2 {
			binary.BigEndian.PutUint16(img.Pix[i:], binary.LittleEndian.Uint16(px[i:]))
		}
		return img, cfg, nil
	}
	img8 := image.NewRGBA(bounds)
	copy(img8.Pix, px)
	return img8, cfg, nil
}

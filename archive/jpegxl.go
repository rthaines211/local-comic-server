package archive

import (
	_ "embed"
	"errors"
	"fmt"
	"image"
	"image/color"
)

// jpegxl/jpegxl.wasm.gz is lib/decode.wasm.gz of github.com/gen2brain/jpegxl
// v0.6.0, unchanged. The package isn't imported for the reasons in avif.go.
// Licenses: LICENSE-jpegxl.txt.

//go:embed jpegxl/jpegxl.wasm.gz
var jxlWasm []byte

var jxlDecoder = newWasmDecoder("jpegxl", jxlWasm)

var errJXL = errors.New("can't read this JPEG XL picture")

// readJXL returns the size of the JPEG XL picture in data, and the picture
// itself unless sizeOnly.
func readJXL(data []byte, sizeOnly bool) (img image.Image, cfg image.Config, err error) {
	if len(data) == 0 {
		return nil, cfg, errJXL
	}
	m, err := jxlDecoder.start()
	if err != nil {
		return nil, cfg, err
	}
	defer m.close()

	in, err := m.alloc(uint64(len(data)), errJXL)
	if err != nil {
		return nil, cfg, err
	}
	facts, err := m.alloc(5*4, errJXL) // width, height, depth, pictures; how long it shows
	if err != nil {
		return nil, cfg, err
	}
	if !m.mem.Write(in, data) {
		return nil, cfg, errJXL
	}
	decode := func(sizeOnly, out uint32) error {
		r, err := m.decode(uint64(in), uint64(len(data)), uint64(sizeOnly), 0,
			uint64(facts), uint64(facts+4), uint64(facts+8), uint64(facts+12), uint64(facts+16), uint64(out))
		if err != nil {
			return fmt.Errorf("%w: %v", errJXL, err)
		}
		if uint32(r[0]) == 0 {
			return errJXL
		}
		return nil
	}
	if err := decode(1, 0); err != nil {
		return nil, cfg, err
	}
	w, _ := m.mem.ReadUint32Le(facts)
	h, _ := m.mem.ReadUint32Le(facts + 4)
	depth, _ := m.mem.ReadUint32Le(facts + 8)
	if w == 0 || h == 0 || w > 1<<20 || h > 1<<20 {
		return nil, cfg, errJXL
	}
	deep := depth == 16
	cfg = image.Config{ColorModel: color.NRGBAModel, Width: int(w), Height: int(h)}
	perPixel := uint64(4)
	if deep {
		cfg.ColorModel = color.NRGBA64Model
		perPixel = 8
	}
	if sizeOnly {
		return nil, cfg, nil
	}

	size := uint64(w) * uint64(h) * perPixel
	out, err := m.alloc(size, errJXL)
	if err != nil {
		return nil, cfg, err
	}
	if err := decode(0, out); err != nil {
		return nil, cfg, err
	}
	px, ok := m.mem.Read(out, uint32(size))
	if !ok {
		return nil, cfg, errJXL
	}
	bounds := image.Rect(0, 0, int(w), int(h))
	if deep { // the high byte first, as Go has it
		img := image.NewNRGBA64(bounds)
		copy(img.Pix, px)
		return img, cfg, nil
	}
	img8 := image.NewNRGBA(bounds)
	copy(img8.Pix, px)
	return img8, cfg, nil
}

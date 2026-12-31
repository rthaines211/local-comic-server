package archive

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"log"
	"math"
	"path/filepath"
	"sync"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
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

const (
	avifAtOnce      = 2    // each can take a few hundred MB for a moment
	avifMemoryPages = 8192 // 64 KiB each: 512 MiB
)

var errAVIF = errors.New("can't read this AVIF picture")

type avifEngine struct {
	rt  wazero.Runtime
	mod wazero.CompiledModule
}

var avifSlots = make(chan struct{}, avifAtOnce)

// The first use compiles the decoder, which takes a moment, and keeps it in the
// cache folder.
var avifEngineOnce = sync.OnceValues(func() (*avifEngine, error) {
	ctx := context.Background()
	rc := wazero.NewRuntimeConfig()
	if !pdfJITAllowed() {
		log.Print("avif: machine code not allowed here, making covers the slow way")
		rc = wazero.NewRuntimeConfigInterpreter()
	}
	rc = rc.
		WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesThreads).
		WithMemoryLimitPages(avifMemoryPages)
	if cbrCacheDir != "" {
		// The evictor only removes folders with an .extracted marker.
		if c, err := wazero.NewCompilationCacheWithDir(filepath.Join(cbrCacheDir, "avif")); err == nil {
			rc = rc.WithCompilationCache(c)
		} else {
			log.Printf("avif: no compile cache: %v", err)
		}
	}
	zr, err := gzip.NewReader(bytes.NewReader(avifWasm))
	if err != nil {
		return nil, err
	}
	code, err := io.ReadAll(zr)
	if err != nil {
		return nil, err
	}
	rt := wazero.NewRuntimeWithConfig(ctx, rc)
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		return nil, err
	}
	mod, err := rt.CompileModule(ctx, code)
	if err != nil {
		return nil, err
	}
	return &avifEngine{rt, mod}, nil
})

// readAVIF returns the size of the AVIF picture in data, and the picture itself
// unless sizeOnly.
//
// ponytail: a picture stored turned (irot, imir) isn't turned back. Scanners
// don't store pages that way; if they start to, covers of those lie on a side.
func readAVIF(data []byte, sizeOnly bool) (img image.Image, cfg image.Config, err error) {
	if len(data) == 0 {
		return nil, cfg, errAVIF
	}
	e, err := avifEngineOnce()
	if err != nil {
		return nil, cfg, fmt.Errorf("starting the avif decoder: %w", err)
	}
	avifSlots <- struct{}{}
	defer func() { <-avifSlots }()

	// A new instance for each picture, with memory of its own, so that a
	// damaged one leaves nothing behind.
	ctx := context.Background()
	m, err := e.rt.InstantiateModule(ctx, e.mod, wazero.NewModuleConfig().WithName("").WithStartFunctions("_initialize"))
	if err != nil {
		return nil, cfg, fmt.Errorf("starting the avif decoder: %w", err)
	}
	defer m.Close(ctx)
	mem := m.Memory()

	alloc := func(n uint64) (uint32, error) {
		if n > avifMemoryPages<<16 {
			return 0, fmt.Errorf("%w: too large", errAVIF)
		}
		r, err := m.ExportedFunction("malloc").Call(ctx, n)
		if err != nil || uint32(r[0]) == 0 {
			return 0, fmt.Errorf("%w: too large", errAVIF)
		}
		return uint32(r[0]), nil
	}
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
		r, err := m.ExportedFunction("decode").Call(ctx, uint64(in), uint64(len(data)), uint64(sizeOnly), 0,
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

func init() {
	decode := func(r io.Reader) (image.Image, error) {
		data, err := io.ReadAll(r)
		if err != nil {
			return nil, err
		}
		img, _, err := readAVIF(data, false)
		return img, err
	}
	config := func(r io.Reader) (image.Config, error) {
		data, err := io.ReadAll(r)
		if err != nil {
			return image.Config{}, err
		}
		_, cfg, err := readAVIF(data, true)
		return cfg, err
	}
	for _, brand := range []string{"avif", "avis", "mif1"} { // mif1: any picture kept this way, AVIF or HEIC
		image.RegisterFormat("avif", "????ftyp"+brand, decode, config)
	}
}

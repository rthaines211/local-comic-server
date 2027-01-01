package archive

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"sync"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

const (
	wasmAtOnce      = 2     // each can take a few hundred MB for a moment
	wasmMemoryPages = 16384 // 64 KiB each: 1 GiB
)

// wasmDecoder is a picture library built to WebAssembly by one of gen2brain's
// packages, with a malloc and a decode. The first use compiles it, which takes a
// moment, and keeps that in the cache folder.
type wasmDecoder struct {
	name   string
	slots  chan struct{}
	engine func() (*wasmEngine, error)
}

type wasmEngine struct {
	rt  wazero.Runtime
	mod wazero.CompiledModule
}

func newWasmDecoder(name string, gz []byte) *wasmDecoder {
	return &wasmDecoder{
		name:   name,
		slots:  make(chan struct{}, wasmAtOnce),
		engine: sync.OnceValues(func() (*wasmEngine, error) { return startWasm(name, gz) }),
	}
}

// wazeroReady has wazero look up its own version, which it writes down at the
// first use without a lock. Every engine calls this first, or two that start at
// once write it together. No folder can have this name, so nothing is made.
var wazeroReady = sync.OnceFunc(func() { _, _ = wazero.NewCompilationCacheWithDir("\x00") })

func startWasm(name string, gz []byte) (*wasmEngine, error) {
	wazeroReady()
	ctx := context.Background()
	rc := wazero.NewRuntimeConfig()
	if !pdfJITAllowed() {
		log.Printf("%s: machine code not allowed here, reading pictures the slow way", name)
		rc = wazero.NewRuntimeConfigInterpreter()
	}
	rc = rc.
		WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesThreads).
		WithMemoryLimitPages(wasmMemoryPages)
	if cbrCacheDir != "" {
		// The evictor only removes folders with an .extracted marker.
		if c, err := wazero.NewCompilationCacheWithDir(filepath.Join(cbrCacheDir, name)); err == nil {
			rc = rc.WithCompilationCache(c)
		} else {
			log.Printf("%s: no compile cache: %v", name, err)
		}
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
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
	return &wasmEngine{rt, mod}, nil
}

// wasmPicture is a decoder at work on one picture. Each has memory of its own,
// so that a damaged one leaves nothing behind.
type wasmPicture struct {
	mod   api.Module
	mem   api.Memory
	close func()
}

// start waits for its turn. Close what it returns.
func (d *wasmDecoder) start() (*wasmPicture, error) {
	e, err := d.engine()
	if err != nil {
		return nil, fmt.Errorf("starting the %s decoder: %w", d.name, err)
	}
	d.slots <- struct{}{}
	ctx := context.Background()
	m, err := e.rt.InstantiateModule(ctx, e.mod, wazero.NewModuleConfig().WithName("").WithStartFunctions("_initialize"))
	if err != nil {
		<-d.slots
		return nil, fmt.Errorf("starting the %s decoder: %w", d.name, err)
	}
	return &wasmPicture{mod: m, mem: m.Memory(), close: func() {
		m.Close(ctx)
		<-d.slots
	}}, nil
}

// alloc takes n bytes of the decoder's memory. bad is the error to wrap.
func (p *wasmPicture) alloc(n uint64, bad error) (uint32, error) {
	if n > wasmMemoryPages<<16 {
		return 0, fmt.Errorf("%w: too large", bad)
	}
	r, err := p.mod.ExportedFunction("malloc").Call(context.Background(), n)
	if err != nil || uint32(r[0]) == 0 {
		return 0, fmt.Errorf("%w: too large", bad)
	}
	return uint32(r[0]), nil
}

func (p *wasmPicture) decode(args ...uint64) ([]uint64, error) {
	return p.mod.ExportedFunction("decode").Call(context.Background(), args...)
}

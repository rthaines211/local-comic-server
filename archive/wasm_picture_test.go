package archive

import (
	"sync"
	"testing"
)

// Two kinds of unusual pictures in one scan start their decoders at once. Only
// the race detector sees it go wrong, in a run where this comes first:
// go test -race ./archive -run DecodersStart
func TestDecodersStartTogether(t *testing.T) {
	old := cbrCacheDir
	cbrCacheDir = t.TempDir()
	t.Cleanup(func() { cbrCacheDir = old })
	var wg sync.WaitGroup
	for name, code := range map[string][]byte{"avif": avifWasm, "jpegxl": jxlWasm} {
		wg.Go(func() {
			e, err := startWasm(name, code)
			if err != nil {
				t.Error(err)
				return
			}
			e.rt.Close(t.Context())
		})
	}
	wg.Wait()
}

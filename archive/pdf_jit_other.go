//go:build !(darwin && cgo)

package archive

import "runtime"

// Without cgo there's no way to ask macOS: see pdf_jit_darwin.go.
func pdfJITAllowed() bool { return runtime.GOOS != "darwin" }

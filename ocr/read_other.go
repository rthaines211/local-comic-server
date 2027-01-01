//go:build !(darwin && cgo)

package ocr

import "io"

// ReadPage is the text on a page, read with tesseract.
func ReadPage(img io.Reader) (string, error) { return RunTesseract(img) }

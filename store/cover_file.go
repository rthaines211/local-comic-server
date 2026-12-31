package store

import (
	"crypto/sha256"
	"encoding/hex"
)

// CoverFile is the name of a saved cover: kind is "comic" or "series". An id is
// as long as the names of the folders and file it is made of, and in Japanese
// four times that, which can be more than a file name may have.
func CoverFile(kind, id string) string {
	name := kind + "_" + id + ".jpg"
	if len(name) <= 255 {
		return name
	}
	if kind == "series" {
		id = FoldName(id) // however its accents are stored
	}
	sum := sha256.Sum256([]byte(id))
	return kind + "_long." + hex.EncodeToString(sum[:]) + ".jpg" // no id of a comic has a dot
}

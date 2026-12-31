package server

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// Finder, Windows and browsers name a second copy after the first: "Saga 001
// copy", "Saga 001 copy 2", "Saga 001 2", "Saga 001 (1)", "Saga 001 - Copy (2)".
// The same in the languages LCS's users are likely to have. "Saga 001 2" can be
// anything, but only files that are the same to the byte count as copies.
var copyNameRe = regexp.MustCompile(`(?i)^(.*?\S)(?: (?:- )?(?:copy|copie|kopie|copia|cópia|kopi|kopia|のコピー)(?: \(?\d{1,3}\)?)?|のコピー(?: ?\d{1,3})?| \(\d{1,3}\)| \d{1,2})$`)

// copyOf is what name is named as a copy of, "" for nothing.
func copyOf(name string) string {
	ext := filepath.Ext(name)
	m := copyNameRe.FindStringSubmatch(strings.TrimSuffix(name, ext))
	if m == nil {
		return ""
	}
	return m[1] + ext
}

// hideCopies leaves out the comics that are exact copies of another one in their
// folder, named so. What the database holds for a copy that was listed goes to
// the comic it is a copy of. No file is touched.
func hideCopies(st *store.Store, sizes fileSizes, entries []seriesEntry, coverDir string, protected func(*store.Series) bool, leave func(store.LeftOut)) error {
	var list []store.ComicTakeover
	for i := range entries {
		e := &entries[i]
		at := func(name string) comicFile { return comicFile{root: e.root, dir: e.comicsDir(), name: name} }
		byName := map[string]string{} // lower case -> as it is on disk
		best := map[string]string{}   // name without its ending -> the listed file
		for _, c := range e.comics {
			byName[strings.ToLower(c)] = c
			if k := comicStem(c); best[k] == "" || comicRank(c) > comicRank(best[k]) {
				best[k] = c
			}
		}
		// The original of a copy, also of a copy of a copy.
		original := map[string]string{}
		for _, c := range e.comics {
			for from := copyOf(c); from != ""; from = copyOf(from) {
				name, listed := byName[strings.ToLower(from)]
				if !listed { // it can be there and not listed, as the CBR beside a CBZ
					name = from
				}
				if sizes.of(at(name)) == 0 || best[comicStem(from)] == "" {
					continue
				}
				if sameComic(st, at(c).path(), at(name).path()) {
					original[c] = best[comicStem(from)]
				}
				break
			}
		}
		drop := map[string]bool{}
		for _, c := range e.comics {
			to := original[c]
			for original[to] != "" {
				to = original[to]
			}
			if to == "" {
				continue
			}
			if id := at(c).id(); st.ComicExists(id) {
				seriesID, err := st.SeriesIDForComic(id)
				if err != nil {
					return err
				}
				sr, err := st.GetSeries(seriesID)
				if err != nil {
					return err
				}
				if protected(sr) {
					continue
				}
				if ok, err := st.CopyMayGo(id, at(to).id()); err != nil {
					return err
				} else if !ok {
					continue
				}
				list = append(list, store.ComicTakeover{Old: id, New: at(to).id(), Filename: to})
			}
			drop[c] = true
			leave(store.LeftOut{Path: at(c).path(), Why: whyExactCopy, Instead: at(to).path()})
		}
		if len(drop) > 0 {
			e.comics = slices.DeleteFunc(slices.Clone(e.comics), func(c string) bool { return drop[c] })
		}
	}
	return takeOver(st, list, coverDir)
}

// sameComic reports whether two files are the same to the byte. Once they were,
// the details that LCS or a tagger writes into one of them don't part them.
func sameComic(st *store.Store, path, original string) bool {
	a, errA := os.Stat(path)
	b, errB := os.Stat(original)
	if errA != nil || errB != nil {
		return false
	}
	now := store.FileCopy{Stamp: stampOf(a), Original: original, OriginalStamp: stampOf(b)}
	was, err := st.FileCopyAt(path)
	if err != nil {
		log.Printf("scanner: copies: %v", err)
		return false
	}
	if was != nil && was.Original != original {
		was = nil
	}
	if was != nil && was.Stamp == now.Stamp && was.OriginalStamp == now.OriginalStamp {
		return was.Same
	}
	if was != nil && was.Same && samePages(path, original) {
		now.Same = true
	} else if a.Size() != b.Size() {
		return false
	} else if now.Same, err = sameBytes(path, original); err != nil {
		log.Printf("scanner: comparing %s with %s: %v", path, original, err)
		return false // asked again in the next scan
	}
	if err := st.SaveFileCopy(path, now); err != nil {
		log.Printf("scanner: copies: %v", err)
	}
	return now.Same
}

func sameBytes(a, b string) (bool, error) {
	type result struct {
		same bool
		err  error
	}
	ch := make(chan result, 1)
	until := time.Now().Add(2 * scanTimeoutFor(a))
	go func() {
		same, err := compareFiles(a, b, until)
		ch <- result{same, err}
	}()
	select {
	case r := <-ch:
		return r.same, r.err
	case <-time.After(time.Until(until)):
		return false, errCompareSlow
	}
}

var errCompareSlow = fmt.Errorf("the drive is too slow")

func compareFiles(a, b string, until time.Time) (bool, error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer fb.Close()
	const chunk = 1 << 20
	bufA, bufB := make([]byte, chunk), make([]byte, chunk)
	for {
		if time.Now().After(until) {
			return false, errCompareSlow
		}
		n, errA := io.ReadFull(fa, bufA)
		m, errB := io.ReadFull(fb, bufB)
		if n != m || !bytes.Equal(bufA[:n], bufB[:m]) {
			return false, nil
		}
		for _, err := range []error{errA, errB} {
			if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
				return false, err
			}
		}
		if errA != nil {
			return errB != nil, nil
		}
	}
}

// samePages reports whether two CBZs hold the same files but for their details.
func samePages(a, b string) bool {
	type part struct {
		size uint64
		sum  uint32
	}
	read := func(path string) map[string]part {
		z, err := zip.OpenReader(path)
		if err != nil {
			return nil
		}
		defer z.Close()
		parts := map[string]part{}
		for _, f := range z.File {
			if !f.FileInfo().IsDir() && !strings.EqualFold(filepath.Base(f.Name), "ComicInfo.xml") {
				parts[f.Name] = part{f.UncompressedSize64, f.CRC32}
			}
		}
		return parts
	}
	pa, pb := read(a), read(b)
	if len(pa) == 0 || len(pa) != len(pb) {
		return false
	}
	for name, p := range pa {
		if pb[name] != p {
			return false
		}
	}
	return true
}

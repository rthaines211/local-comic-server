package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/sync/errgroup"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/server"
)

// unpacked is what -unpack says last: what LCS's own reader needs besides the
// pages.
type unpacked struct {
	Pages  int    `json:"pages"`
	Title  string `json:"title,omitempty"`
	Series string `json:"series,omitempty"`
	Number string `json:"number,omitempty"`
	// RightToLeft: the comic says that it is read that way.
	RightToLeft bool `json:"right_to_left,omitempty"`
}

// unpackComic does -unpack for a comic someone double-clicked in Finder, which
// needs no library and no running server: its pages go into dir as 1.jpg, 2.png
// and so on. After each page it says how far it is ("12/200"), and at the end an
// unpacked as JSON. The error is in words for the user.
func unpackComic(path, dir string, out io.Writer) error {
	cache, err := os.MkdirTemp("", "lcs-unpack-")
	if err != nil {
		return errors.New(inWords(err))
	}
	defer os.RemoveAll(cache)
	archive.SetCBRCacheDir(cache)
	r, err := archive.Open(path)
	if err == nil && r.PageCount() == 0 {
		r.Close()
		err = archive.ErrEmpty
	}
	if err != nil {
		return errors.New(server.WhyNotOpened(path, err))
	}
	defer r.Close()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return errors.New(inWords(err))
	}
	total := r.PageCount()
	var say sync.Mutex
	var done, bad atomic.Int64
	var firstBad atomic.Value
	var work errgroup.Group
	work.SetLimit(min(4, max(1, runtime.NumCPU())))
	for i := range total {
		work.Go(func() error {
			err := unpackPage(r, i, dir)
			var full *diskError
			if errors.As(err, &full) {
				return err
			}
			if err != nil { // the reader shows that page as damaged
				bad.Add(1)
				firstBad.CompareAndSwap(nil, err)
			}
			say.Lock()
			defer say.Unlock()
			fmt.Fprintf(out, "%d/%d\n", done.Add(1), total)
			return nil
		})
	}
	if err := work.Wait(); err != nil {
		return errors.New(inWords(err))
	}
	if int(bad.Load()) == total {
		return errors.New(server.WhyNotOpened(path, firstBad.Load().(error)))
	}
	said := unpacked{Pages: total}
	if epub, ok := r.(*archive.EPUBReader); ok {
		said.RightToLeft = epub.RightToLeft
	}
	if info, err := metadata.ParseComicInfo(r.ComicInfoXML()); err == nil && info != nil {
		said.Title, said.Series, said.Number = info.Title, info.Series, info.Number
		said.RightToLeft = said.RightToLeft || info.RightToLeft
	}
	return json.NewEncoder(out).Encode(said)
}

// diskError is for what goes wrong with the copy, not with the comic.
type diskError struct{ error }

func (e *diskError) Unwrap() error { return e.error }

func unpackPage(r archive.Reader, i int, dir string) error {
	rc, contentType, err := r.PageAt(i)
	if err != nil {
		return err
	}
	defer rc.Close()
	kind := strings.TrimPrefix(contentType, "image/")
	if kind == "jpeg" {
		kind = "jpg"
	}
	if kind == "" || strings.ContainsAny(kind, "/\\. ;") {
		kind = "img"
	}
	name := filepath.Join(dir, fmt.Sprintf("%d.%s", i+1, kind))
	f, err := os.Create(name)
	if err != nil {
		return &diskError{err}
	}
	w := &wrote{f: f}
	_, err = io.Copy(w, rc)
	if cerr := f.Close(); cerr != nil && w.err == nil {
		w.err = cerr
	}
	if w.err != nil {
		return &diskError{w.err}
	}
	if err != nil {
		os.Remove(name)
	}
	return err
}

// wrote tells a full disk from a comic that can't be read.
type wrote struct {
	f   *os.File
	err error
}

func (w *wrote) Write(b []byte) (n int, err error) {
	if n, err = w.f.Write(b); err != nil {
		w.err = err
	}
	return n, err
}

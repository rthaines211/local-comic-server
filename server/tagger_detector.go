package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/rthaines211/gutter-server/ocr"
	"github.com/rthaines211/gutter-server/tagger"
)

// notePageServed records that the reader just served a page; the tagger worker
// yields while this is recent. Called from the page handler.
func (s *Server) notePageServed() { s.lastPageServed.Store(time.Now().UnixNano()) }

func (s *Server) RecentlyActive() bool {
	last := s.lastPageServed.Load()
	return last != 0 && time.Since(time.Unix(0, last)) < 30*time.Second
}

// awayOr is err, as a tagger.ErrAway when the file can't be read at all: then its
// drive went away, and err says nothing about the comic.
func awayOr(file string, err error) error {
	f, ferr := os.Open(file)
	if ferr == nil {
		_, ferr = f.Read(make([]byte, 1))
		f.Close()
	}
	if ferr != nil && !errors.Is(ferr, io.EOF) {
		return fmt.Errorf("%w: %w", tagger.ErrAway, ferr)
	}
	return err
}

func (s *Server) PageMeta(comicID string) (int, []string, error) {
	absPath, err := s.resolveComicPath(comicID)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w", tagger.ErrAway, err)
	}
	cached, err := openComic(absPath, false) // the tagger goes through the whole library
	if err != nil {
		return 0, nil, awayOr(absPath, err)
	}
	defer cached.release()
	cached.mu.RLock()
	defer cached.mu.RUnlock()
	return cached.reader.PageCount(), cached.reader.PageNames(), nil
}

// Detect runs OCR synchronously (filling the ocrtext cache) then merges
// structural + OCR candidates — the same logic the on-demand handler uses.
func (s *Server) Detect(comicID string) ([]tagger.DetectedChapter, error) {
	absPath, err := s.resolveComicPath(comicID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", tagger.ErrAway, err)
	}
	cached, err := getArchive(absPath)
	if err != nil {
		return nil, awayOr(absPath, err)
	}
	defer cached.release()
	cached.mu.RLock()
	pageCount := cached.reader.PageCount()
	cached.mu.RUnlock()

	if s.ocrRunner != nil {
		textKey := ocrTextKey(comicID, absPath) // before it is read
		pageAt := func(i int) (io.ReadCloser, error) {
			rc, _, err := cached.pageAt(i)
			return rc, err
		}
		if textMap, err := ocr.OCRComic(context.Background(), pageCount, pageAt, s.ocrRunner); err == nil {
			s.Cache.Set(textKey, textMap)
		} else if err := awayOr(absPath, err); errors.Is(err, tagger.ErrAway) {
			return nil, err
		}
	}
	out := []tagger.DetectedChapter{}
	for _, c := range s.detectCandidates(comicID, nil) {
		out = append(out, tagger.DetectedChapter{Page: c.Page, Title: c.Title, Confidence: c.Confidence})
	}
	return out, nil
}

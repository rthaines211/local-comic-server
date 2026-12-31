package server

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// What people and other programs keep with a series' comics: a picture for its
// cover, Mylar's series.json, and a folder above named after the publisher.

const (
	seriesJSON        = "series.json"
	maxSeriesJSON     = 1 << 20
	maxFolderCover    = 64 << 20
	folderCoverPrefix = "picture " // of the stamp of a cover made from one
)

// keptFiles are the names of such files in one folder, "" for none.
type keptFiles struct{ cover, details string }

var (
	coverNames = []string{"cover", "folder", "poster"} // the first one there is wins
	coverExts  = []string{".jpg", ".jpeg", ".png", ".webp"}
)

// findKept picks them out of what is in a folder.
func findKept(entries []fs.DirEntry) keptFiles {
	var k keptFiles
	best := len(coverNames) * len(coverExts)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := strings.ToLower(e.Name())
		if name == seriesJSON {
			k.details = e.Name()
			continue
		}
		ext := filepath.Ext(name)
		n, x := slices.Index(coverNames, strings.TrimSuffix(name, ext)), slices.Index(coverExts, ext)
		if n < 0 || x < 0 {
			continue
		}
		if rank := n*len(coverExts) + x; rank < best {
			best, k.cover = rank, e.Name()
		}
	}
	return k
}

// folderFacts works out what is kept with the comics of e. kept has every folder
// of this scan with such files, and was is what the last scan found: a file that
// can't be read now, or is half written, leaves that as it is.
func folderFacts(e seriesEntry, kept map[string]keptFiles, was store.FolderFacts) store.FolderFacts {
	f := store.FolderFacts{AbovePublisher: publisherAbove(e)}
	if e.loose {
		return f // what lies beside them isn't theirs alone
	}
	dirs := []string{e.dir}
	for _, tw := range e.twins { // Mylar's own folder can be the twin
		if !tw.loose {
			dirs = append(dirs, tw.dir)
		}
	}
	haveDetails := false
	for _, dir := range dirs {
		k := kept[dir]
		if k.cover != "" && f.Cover == "" {
			path := filepath.Join(dir, k.cover)
			rel, err := filepath.Rel(e.dir, path)
			if fi, serr := os.Stat(path); err == nil && serr == nil && fi.Mode().IsRegular() {
				f.Cover, f.CoverStamp = rel, folderCoverPrefix+noteStamp(fi.Size(), fi.ModTime().UnixMilli())
			} else if serr != nil && !errors.Is(serr, fs.ErrNotExist) {
				f.Cover, f.CoverStamp = was.Cover, was.CoverStamp
			}
		}
		if k.details != "" && !haveDetails {
			haveDetails = true
			path := filepath.Join(dir, k.details)
			stamp := comicStamp(path)
			if stamp == was.Stamp && stamp != "" {
				f.Name, f.Publisher, f.Description, f.Year, f.Stamp = was.Name, was.Publisher, was.Description, was.Year, was.Stamp
				continue
			}
			info, err := readSeriesJSON(path)
			if err != nil {
				log.Printf("scanner: %s: %v", path, err)
				f.Name, f.Publisher, f.Description, f.Year, f.Stamp = was.Name, was.Publisher, was.Description, was.Year, was.Stamp
				continue
			}
			f.Name, f.Publisher, f.Description, f.Year, f.Stamp = nameWithYear(info), info.Publisher, info.Description, info.Year, stamp
		}
	}
	return f
}

func readSeriesJSON(path string) (*metadata.SeriesInfo, error) {
	data, err := readSmall(path, maxSeriesJSON)
	if err != nil {
		return nil, err
	}
	return metadata.ParseSeriesJSON(data)
}

var errTooLarge = errors.New("the file is too large")

// readSmall reads a file that isn't larger than limit.
func readSmall(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = errTooLarge
	}
	return data, err
}

// nameWithYear is a series' name as folders have it, "Saga (2012)": there are
// four series called Batman.
func nameWithYear(info *metadata.SeriesInfo) string {
	if len(parse.Words(info.Name)) == 0 {
		return ""
	}
	if info.Year == 0 || parse.ParseFolder(info.Name).Year != 0 {
		return info.Name
	}
	return fmt.Sprintf("%s (%d)", info.Name, info.Year)
}

// publisherAbove is the publisher that the nearest folder above a series is
// named after, up to and with the library folder: "Marvel/X-Men".
func publisherAbove(e seriesEntry) string {
	for dir := e.above(); inside(dir, e.root); dir = filepath.Dir(dir) {
		if p := metadata.PublisherFolder(filepath.Base(dir)); p != "" {
			return p
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	return ""
}

// folderCover makes a series' cover from the picture kept in its folder.
func folderCover(sr *store.Series) (coverPicture, error) {
	path := filepath.Join(sr.FolderPath, sr.Cover)
	data, err := readSmall(path, maxFolderCover)
	if err != nil {
		return coverPicture{}, err
	}
	src := coverSource{path: path}
	img, err := src.decode(data)
	if err != nil {
		return coverPicture{}, fmt.Errorf("%w: %w", errNoCoverPage, err)
	}
	small, err := smallCover(img)
	if err != nil {
		return coverPicture{}, fmt.Errorf("%w: %w", errNoCoverPage, err)
	}
	return coverPicture{withNote(small, coverNote(sr.CoverStamp)), "image/jpeg", true}, nil
}

// coverOf makes a series' cover: from the picture in its folder, or from its
// comics (seriesCover) when there is none or it is no picture. That one then has
// the stamp of the picture, so that it isn't tried again until it changes.
func coverOf(sr *store.Series, paths []string) (coverPicture, error) {
	if sr.Cover == "" {
		return seriesCover(paths)
	}
	cover, err := folderCover(sr)
	switch {
	case err == nil:
		return cover, nil
	case errors.Is(err, fs.ErrNotExist): // gone since the scan
		return seriesCover(paths)
	}
	log.Printf("cover of %s: not from %s: %v", sr.Name, sr.Cover, err)
	cover, cerr := seriesCover(paths)
	if cover.made && (errors.Is(err, errNoCoverPage) || errors.Is(err, errTooLarge)) {
		_, picture := splitNote(cover.data)
		cover.data = withNote(picture, coverNote(sr.CoverStamp))
	}
	return cover, cerr
}

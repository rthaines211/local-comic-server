package store

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rthaines211/gutter-server/match/parse"
)

// Comics that lie loose in a library folder, in no series folder, are grouped
// into series by their names (server.looseEntries), and so are those of a
// folder that mixes series (server.splitMixed). series.folder_path is
// unique and says what a series is called, so such a series gets a made-up
// path: "<folder>/.loose/<name>". Nothing is ever there, and it can't clash with
// a real series, because a scan doesn't look into hidden folders.
const looseDir = ".loose"

// LooseFolder is the made-up folder of the loose series name in dir.
func LooseFolder(dir, name string) string {
	return filepath.Join(dir, looseDir, name)
}

// IsLoose reports whether folderPath is a loose series' made-up folder.
func IsLoose(folderPath string) bool {
	return filepath.Base(filepath.Dir(filepath.Clean(folderPath))) == looseDir
}

// DiskFolder is the folder a series' comics are in on disk: folderPath, or
// the one that holds them all for a loose series.
func DiskFolder(folderPath string) string {
	if IsLoose(folderPath) {
		return filepath.Dir(filepath.Dir(filepath.Clean(folderPath)))
	}
	return folderPath
}

// within reports whether p is dir or in it.
func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

var (
	looseTagRe = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]`)
	// "001", "01 - The Beginning", "#3 Home": the number comes first, so the
	// name says nothing of the series.
	looseNumberFirstRe = regexp.MustCompile(`^(?:#?\d+(?:\.\d+)?|#\d.*|\d{1,3}\s*[-–.:]\s.*)$`)
	// "1 of 4" is number 1.
	looseOfRe = regexp.MustCompile(`(?i)\s+of\s+\d+\b`)
	// Where the number starts when more follows it: "Batman 024 Every Epilogue
	// Part 2", "Saga #7 Home". Without the zero or # it could be the title's
	// ("100 Bullets 001").
	looseSureRe = regexp.MustCompile(`^(.*?\S)\s+(?:#\s*\d|0\d{1,3}(?:\.\d+)?\b)`)
	// "Batman 125 - Failsafe".
	looseDashRe    = regexp.MustCompile(`^(.*?\S)\s+\d{1,4}\s+[-–]\s`)
	looseChapterRe = regexp.MustCompile(`(?i)\s+(?:c|(?:ch\.?|chapter)\s*)\d+(?:\.\d+)?\b.*$`)
	looseVolumeRe  = regexp.MustCompile(`(?i)\s+(?:v|(?:vol\.?|volume)\s*)\d+\b.*$`)
	looseBookRe    = regexp.MustCompile(`(?i)\s+(?:tpb|hc|hardcover|omnibus)$`)
)

// LooseSeriesName is the series that a comic outside any series folder belongs
// to, from its file name: "Batman 001 (2016).cbz" is in "Batman". The year is
// left out, because it is often the issue's own and would split the series.
// fallback is for a name that has only a number.
func LooseSeriesName(filename, fallback string) string {
	name := strings.TrimSuffix(filename, filepath.Ext(filename))
	if !strings.Contains(strings.TrimSpace(name), " ") { // "Saga_001", "Saga.001.2012"
		name = strings.NewReplacer("_", " ", ".", " ").Replace(name)
	}
	name = strings.Join(strings.Fields(looseTagRe.ReplaceAllString(name, " ")), " ")
	name = looseOfRe.ReplaceAllString(name, "")
	name = looseChapterRe.ReplaceAllString(name, "")
	if looseNumberFirstRe.MatchString(name) {
		return fallback
	}
	if m := looseSureRe.FindStringSubmatch(name); m != nil {
		name = m[1]
	} else if m := looseDashRe.FindStringSubmatch(name); m != nil {
		name = m[1]
	} else {
		name = parse.ParseFile(name + ".cbz").Series
	}
	for _, re := range []*regexp.Regexp{looseVolumeRe, looseBookRe} {
		name = re.ReplaceAllString(name, "")
	}
	name = strings.Trim(name, " -–_,:#")
	if name == "" || SlugifyName(name) == "" {
		return fallback
	}
	return name
}

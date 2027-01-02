// Package otherapps reads what other comic apps keep about someone's comics: the
// places in a YACReader library or a ComicRack database, and ComicRack's reading
// lists. It only reads, from a copy it was given.
package otherapps

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"html"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// Comic is a comic that the other app has a place for.
type Comic struct {
	// Path is its file as far up as the app knows, with "/" between folders.
	Path   string
	Size   int64  // of the file, 0 when not known
	Hash   string // YACReader's, "" when not known
	Series string
	Number string
	VineID int // ComicVine's issue

	Pages int // 0 when not known
	Page  int // the one it is open at, from 0
	Read  bool
	At    time.Time // when it was last read, zero when not known
}

// Library is what was read.
type Library struct {
	App    string
	Comics []Comic // those that were read or begun
	All    int     // comics in it
}

// Problem is why a file can't be used, in words for who picked it.
type Problem string

func (p Problem) Error() string { return string(p) }

const (
	YACReader = "YACReader"
	ComicRack = "ComicRack"

	notKnown = Problem("This is no YACReader library and no ComicRack database. Choose library.ydb from YACReader's .yacreaderlibrary folder, or ComicRack's ComicDb.xml.")
)

// Read reads a library.ydb, a ComicDb.xml, or a zip with that in it, as ComicRack
// makes for a backup.
func Read(file string) (*Library, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	head := make([]byte, 16)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	switch head = head[:n]; {
	case string(head) == "SQLite format 3\x00":
		return readYACReader(file)
	case bytes.HasPrefix(head, []byte("PK\x03\x04")):
		zr, err := zip.OpenReader(file)
		if err != nil {
			return nil, Problem("This zip is damaged or cut off. Copy it again, or choose ComicDb.xml itself.")
		}
		defer zr.Close()
		for _, z := range zr.File {
			if strings.EqualFold(path.Base(strings.ReplaceAll(z.Name, `\`, "/")), "ComicDb.xml") {
				rc, err := z.Open()
				if err != nil {
					return nil, notKnown
				}
				defer rc.Close()
				return readComicRack(rc)
			}
		}
		return nil, Problem("There is no ComicDb.xml in this zip.")
	}
	return readComicRack(f)
}

// xmlReader gives a decoder for what a Windows program wrote: with or without a
// mark at the start, in UTF-8 or UTF-16, and with the characters that no XML may
// hold, which come from comics' own details.
func xmlReader(r io.Reader) *xml.Decoder {
	d := xml.NewDecoder(&cleaned{r: bufio.NewReaderSize(r, 64<<10)})
	d.Strict = false
	d.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil } // it is UTF-8 by now
	return d
}

// cleaned is r as UTF-8 without what XML can't hold.
type cleaned struct {
	r     *bufio.Reader
	order int // of UTF-16: 1 little end first, 2 big; -1 for UTF-8, 0 not known yet
	out   []byte
}

func (c *cleaned) Read(p []byte) (int, error) {
	for len(c.out) == 0 {
		if err := c.fill(); err != nil {
			return 0, err
		}
	}
	n := copy(p, c.out)
	c.out = c.out[n:]
	return n, nil
}

func (c *cleaned) fill() error {
	if c.order == 0 {
		c.order = -1
		b, _ := c.r.Peek(3)
		switch {
		case bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}):
			c.r.Discard(3)
		case bytes.HasPrefix(b, []byte{0xFF, 0xFE}):
			c.order = 1
			c.r.Discard(2)
		case bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
			c.order = 2
			c.r.Discard(2)
		case len(b) >= 2 && b[0] == '<' && b[1] == 0:
			c.order = 1
		case len(b) >= 2 && b[0] == 0 && b[1] == '<':
			c.order = 2
		}
	}
	if c.order > 0 {
		r, err := c.unit()
		if err != nil {
			return err
		}
		if utf16.IsSurrogate(r) {
			low, err := c.unit()
			if err != nil {
				return err
			}
			r = utf16.DecodeRune(r, low)
		}
		if allowed(r) {
			c.out = []byte(string(r))
		}
		return nil
	}
	r, size, err := c.r.ReadRune()
	if err != nil {
		return err
	}
	if r == utf8.RuneError && size == 1 { // it says another encoding at its top: an old Western one
		c.r.UnreadRune()
		b, _ := c.r.ReadByte()
		r = rune(b)
	}
	if r == '&' { // "&#x1F;" is no more allowed than the character
		b, _ := c.r.Peek(10)
		if end := bytes.IndexByte(b, ';'); end > 1 && b[0] == '#' {
			num, base := string(b[1:end]), 10
			if num[0] == 'x' || num[0] == 'X' {
				num, base = num[1:], 16
			}
			if n, err := strconv.ParseInt(num, base, 32); err == nil && !allowed(rune(n)) {
				c.r.Discard(end + 1)
				return nil
			}
		}
	}
	if allowed(r) {
		c.out = []byte(string(r))
	}
	return nil
}

func (c *cleaned) unit() (rune, error) {
	a, err := c.r.ReadByte()
	if err != nil {
		return 0, err
	}
	b, err := c.r.ReadByte()
	if err != nil {
		return 0, err
	}
	if c.order == 2 {
		a, b = b, a
	}
	return rune(a) | rune(b)<<8, nil
}

func allowed(r rune) bool {
	return r == '\t' || r == '\n' || r == '\r' || r >= 0x20 && r <= 0xD7FF || r >= 0xE000 && r <= 0xFFFD || r >= 0x10000 && r <= 0x10FFFF
}

// number reads a whole number out of text, and none for anything else.
type number int

func (n *number) UnmarshalText(b []byte) error {
	v, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	*n = number(v)
	return nil
}

type rackBook struct {
	File         string `xml:"File,attr"`
	Series       string
	Number       string
	PageCount    number
	CurrentPage  number
	LastPageRead number
	Opened       string `xml:"Opened"`
	OpenedTime   string `xml:"OpenedTime"`
	FileSize     string
	FileSizeAttr string `xml:"FileSize,attr"`
}

// readAt is how far a comic is read when ComicRack calls it read: 95 percent, as
// it is set unless someone changed it.
const readAt = 95

func readComicRack(r io.Reader) (*Library, error) {
	d := xmlReader(r)
	lib := &Library{App: ComicRack}
	root, books := false, 0
	for {
		t, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			if !root {
				return nil, notKnown
			}
			return nil, Problem("This ComicRack database is damaged or cut off. Close ComicRack and copy it again.")
		}
		el, ok := t.(xml.StartElement)
		if !ok {
			continue
		}
		if !root {
			if el.Name.Local != "ComicDatabase" {
				return nil, notKnown
			}
			root = true
			continue
		}
		switch el.Name.Local {
		case "Books":
			books++ // what follows in lists has other Books
		case "ComicLists", "Lists", "WatchFolders", "BlackList":
			if err := d.Skip(); err != nil {
				return nil, Problem("This ComicRack database is damaged or cut off. Close ComicRack and copy it again.")
			}
		case "Book":
			if books != 1 {
				continue
			}
			var b rackBook
			if err := d.DecodeElement(&b, &el); err != nil {
				return nil, Problem("This ComicRack database is damaged or cut off. Close ComicRack and copy it again.")
			}
			lib.All++
			if c, ok := b.comic(); ok {
				lib.Comics = append(lib.Comics, c)
			}
		}
	}
	if !root {
		return nil, notKnown
	}
	return lib, nil
}

func (b *rackBook) comic() (Comic, bool) {
	page, last, pages := int(b.CurrentPage), int(b.LastPageRead), int(b.PageCount)
	c := Comic{Path: slashes(b.File), Series: strings.TrimSpace(b.Series), Number: strings.TrimSpace(b.Number), Pages: max(pages, 0)}
	if b.FileSize == "" {
		b.FileSize = b.FileSizeAttr
	}
	c.Size, _ = strconv.ParseInt(strings.TrimSpace(b.FileSize), 10, 64)
	c.Read = last > 0 && pages > 0 && (last+1)*100/pages >= readAt
	if page <= 0 {
		page = last
	}
	c.Page = page
	for _, s := range []string{b.OpenedTime, b.Opened} {
		if at := netTime(s); !at.IsZero() {
			c.At = at
			break
		}
	}
	return c, c.Path != "" && (c.Read || page > 0)
}

// netTime reads a time as .NET writes it: with the zone, or of this computer's. Year
// 1 is its word for never.
func netTime(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return sensible(t)
		}
	}
	return time.Time{}
}

// sensible is t, or zero for one before there were such apps or still to come.
func sensible(t time.Time) time.Time {
	if t.Year() < 2000 || t.After(time.Now().Add(24*time.Hour)) {
		return time.Time{}
	}
	return t
}

func slashes(p string) string { return strings.ReplaceAll(strings.TrimSpace(p), `\`, "/") }

// List is a ComicRack reading list.
type List struct {
	Name  string
	Books []Book
}

// Book is one comic of a List, as far as the list tells.
type Book struct {
	Series string
	Number string
	Volume int // the year the series began, or 1, 2, 3; 0 when not told
	Year   int // of the comic, 0 when not told
	Format string
	File   string // its name, without the folder
	VineID int    // ComicVine's issue
}

const (
	listBytes = 32 << 20
	notAList  = Problem("This is no ComicRack reading list. Its name ends in .cbl.")
)

// ReadList reads a .cbl file: ComicRack's own, or the newer one in JSON.
func ReadList(r io.Reader, file string) (*List, error) {
	b, err := io.ReadAll(io.LimitReader(r, listBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > listBytes {
		return nil, Problem("This file is too large for a reading list.")
	}
	var l *List
	if s := bytes.TrimSpace(bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})); len(s) > 0 && s[0] == '{' {
		l, err = jsonList(s)
	} else {
		l, err = xmlList(b)
	}
	if err != nil {
		return nil, err
	}
	if l.Name = strings.TrimSpace(html.UnescapeString(l.Name)); l.Name == "" {
		l.Name = strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	}
	for i := range l.Books {
		k := &l.Books[i] // some programs escape twice
		k.Series, k.Number, k.Format = strings.TrimSpace(html.UnescapeString(k.Series)), strings.TrimSpace(html.UnescapeString(k.Number)), strings.TrimSpace(k.Format)
		k.Volume, k.Year = max(k.Volume, 0), max(k.Year, 0)
		k.File = path.Base(slashes(k.File))
		if k.File == "." {
			k.File = ""
		}
	}
	return l, nil
}

func xmlList(b []byte) (*List, error) {
	var x struct {
		XMLName xml.Name `xml:"ReadingList"`
		Name    string
		Books   []struct {
			Series   string `xml:"Series,attr"`
			Number   string `xml:"Number,attr"`
			Volume   number `xml:"Volume,attr"`
			Year     number `xml:"Year,attr"`
			Format   string `xml:"Format,attr"`
			FileName string
			Database []struct {
				Name  string `xml:"Name,attr"`
				Issue number `xml:"Issue,attr"`
			}
		} `xml:"Books>Book"`
		Matchers struct {
			Any []struct{} `xml:",any"`
		}
	}
	if err := xmlReader(bytes.NewReader(b)).Decode(&x); err != nil {
		return nil, notAList
	}
	if len(x.Books) == 0 {
		if len(x.Matchers.Any) > 0 {
			return nil, Problem("This is a smart list: it holds rules and no comics. In ComicRack, export it as a normal list.")
		}
		return nil, Problem("This reading list is empty.")
	}
	l := &List{Name: x.Name}
	for _, k := range x.Books {
		book := Book{Series: k.Series, Number: k.Number, Volume: int(k.Volume), Year: int(k.Year), Format: k.Format, File: k.FileName}
		for _, db := range k.Database {
			if strings.EqualFold(db.Name, "cv") || strings.EqualFold(db.Name, "comicvine") {
				book.VineID = max(int(db.Issue), 0)
			}
		}
		l.Books = append(l.Books, book)
	}
	return l, nil
}

// loose is text that may come as a number.
type loose string

func (l *loose) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) != nil {
		s = string(b)
	}
	if s != "null" {
		*l = loose(s)
	}
	return nil
}

func (l loose) int() int {
	n, _ := strconv.Atoi(strings.TrimSpace(string(l)))
	return n
}

func jsonList(b []byte) (*List, error) {
	var x struct {
		ListDetails struct {
			Name string `json:"name"`
		} `json:"listDetails"`
		IssueList []struct {
			SeriesName      loose `json:"seriesName"`
			SeriesStartYear loose `json:"seriesStartYear"`
			IssueNumber     loose `json:"issueNumber"`
			IssueCoverDate  loose `json:"issueCoverDate"`
			ID              []struct {
				Name  string `json:"name"`
				Issue loose  `json:"issue"`
			} `json:"id"`
		} `json:"issueList"`
	}
	if err := json.Unmarshal(b, &x); err != nil {
		var wrong *json.UnmarshalTypeError
		if !errors.As(err, &wrong) {
			return nil, notAList
		}
	}
	if len(x.IssueList) == 0 {
		return nil, notAList
	}
	l := &List{Name: x.ListDetails.Name}
	for _, k := range x.IssueList {
		book := Book{Series: string(k.SeriesName), Number: string(k.IssueNumber), Volume: k.SeriesStartYear.int()}
		if d := string(k.IssueCoverDate); len(d) >= 4 {
			book.Year = loose(d[:4]).int()
		}
		for _, id := range k.ID {
			if n := strings.ToLower(id.Name); n == "cv" || n == "comicvine" || n == "comic vine" {
				book.VineID = max(id.Issue.int(), 0)
			}
		}
		l.Books = append(l.Books, book)
	}
	return l, nil
}

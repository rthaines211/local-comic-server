package archive

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/rthaines211/gutter-server/metadata"
)

// A comic ePUB is a zip of small web pages with one picture each. Nothing is
// laid out here: the book's own reading order (the "spine" of its package
// file) is followed, and each web page stands for the pictures in it. A book
// of text can't be shown that way and is refused, as is a copy-locked one.
//
// SpinRack does the same for files opened on the iPad (lib/services/epub.dart
// there): keep the rules and limits of the two alike.

// ErrEPUB marks an ePUB this server can't show, as opposed to a file that
// couldn't be read. ErrEPUBLocked and ErrEPUBText say why.
var (
	ErrEPUB       = errors.New("can't show this ePUB")
	ErrEPUBLocked = fmt.Errorf("%w: copy-locked by the store it came from", ErrEPUB)
	ErrEPUBText   = fmt.Errorf("%w: a text book, not a comic", ErrEPUB)
)

const (
	epubMaxFile   = 16 << 20  // one package file or web page
	epubMaxMarkup = 128 << 20 // all of them

	// A web page with more letters per picture than this isn't only pictures: they
	// may be the words of its balloons.
	epubPageLetters = 100
	// Text-only pages (credits, a translator's note) are left out of a comic.
	// Past this much text for the number of pictures, it's a novel.
	epubFreeLetters       = 3000
	epubLettersPerPicture = 1000

	epubMaxCoverPixels = 50_000_000
)

// IsEPUB reports whether a file name is an ePUB's.
func IsEPUB(name string) bool { return strings.EqualFold(filepath.Ext(name), ".epub") }

// EPUBReader serves the pictures of a comic ePUB in the book's reading order.
type EPUBReader struct {
	CBZReader
	RightToLeft bool // the book says its pages turn right to left
	contents    []metadata.OutlineItem
}

// OpenEPUB opens a comic ePUB. A zip called .epub with no book in it is read
// as a CBZ.
func OpenEPUB(path string) (*EPUBReader, error) {
	zr, err := openWholeZip(path)
	if err != nil {
		return nil, fmt.Errorf("opening epub: %w", err)
	}
	book, err := readEPUB(zr.Reader)
	if err == nil && book != nil {
		err = book.addCover()
	}
	if err != nil {
		zr.Close()
		return nil, fmt.Errorf("opening epub: %w", err)
	}
	if book == nil {
		zr.Close()
		r, err := OpenCBZ(path)
		if err != nil {
			return nil, err
		}
		return &EPUBReader{CBZReader: *r}, nil
	}
	r := &EPUBReader{RightToLeft: book.rightToLeft(), contents: book.contents()}
	r.zr, r.pages, r.types = zr, book.pages, book.types
	if r.comicXML = book.ownComicInfo(); r.comicXML == nil {
		r.comicXML = book.comicInfo()
	}
	return r, nil
}

// CheckEPUB returns an ErrEPUB when the ePUB at path isn't a comic that can be
// shown, without reading its pictures.
func CheckEPUB(path string) (err error) {
	defer caught(path, &err)
	zr, err := openWholeZip(path)
	if err != nil {
		return err
	}
	defer zr.Close()
	_, err = readEPUB(zr.Reader)
	return err
}

// epubPackage is the package file (.opf). encoding/xml matches these names in
// any namespace, which is how ePUB 2 and 3 both fit.
type epubPackage struct {
	Metadata struct {
		Titles       []string      `xml:"title"`
		Creators     []epubCreator `xml:"creator"`
		Contributors []epubCreator `xml:"contributor"`
		Publisher    string        `xml:"publisher"`
		Description  string        `xml:"description"`
		Subjects     []string      `xml:"subject"`
		Dates        []struct {
			Event string `xml:"event,attr"`
			Text  string `xml:",chardata"`
		} `xml:"date"`
		Metas []epubMeta `xml:"meta"`
	} `xml:"metadata"`
	Items []epubItem `xml:"manifest>item"`
	Spine struct {
		Direction string `xml:"page-progression-direction,attr"`
		Toc       string `xml:"toc,attr"`
		Refs      []struct {
			ID string `xml:"idref,attr"`
		} `xml:"itemref"`
	} `xml:"spine"`
	Guide []struct {
		Type string `xml:"type,attr"`
		Href string `xml:"href,attr"`
	} `xml:"guide>reference"`
}

type epubCreator struct {
	ID   string `xml:"id,attr"`
	Role string `xml:"role,attr"`
	Name string `xml:",chardata"`
}

type epubMeta struct {
	ID       string `xml:"id,attr"`
	Name     string `xml:"name,attr"`
	Content  string `xml:"content,attr"`
	Property string `xml:"property,attr"`
	Refines  string `xml:"refines,attr"`
	Text     string `xml:",chardata"`
}

type epubItem struct {
	ID         string `xml:"id,attr"`
	Href       string `xml:"href,attr"`
	Type       string `xml:"media-type,attr"`
	Properties string `xml:"properties,attr"`
}

type epubBook struct {
	files   []*zip.File
	byName  map[string]*zip.File // and by lower-case name, for sloppy links
	base    string               // the package file's folder
	pkg     epubPackage
	byID    map[string]epubItem
	mime    map[*zip.File]string // what the manifest says each file is
	budget  int64                // bytes of markup left to read
	pages   []*zip.File
	starts  map[*zip.File]int    // the first page of each web page in the spine, or the one after it
	types   map[*zip.File]string // content type of a page whose name has no extension for it
	letters int                  // on pages left out
}

// readEPUB returns nil and no error for a zip with no package file.
func readEPUB(zr *zip.Reader) (*epubBook, error) {
	b := &epubBook{
		files: zr.File, byName: map[string]*zip.File{}, byID: map[string]epubItem{},
		mime: map[*zip.File]string{}, types: map[*zip.File]string{}, starts: map[*zip.File]int{}, budget: epubMaxMarkup,
	}
	for _, f := range zr.File {
		name := strings.TrimPrefix(strings.ReplaceAll(f.Name, `\`, "/"), "/")
		if low := strings.ToLower(name); b.byName[low] == nil {
			b.byName[low] = f
		}
		b.byName[name] = f
	}
	if err := b.checkLock(); err != nil {
		return nil, err
	}
	opf := b.packageFile()
	if opf == nil {
		return nil, nil
	}
	data, err := b.markup(opf)
	if err != nil {
		return nil, err
	}
	if err := decodeXML(data, &b.pkg); err != nil {
		return nil, fmt.Errorf("%w: its package file is damaged: %v", ErrEPUB, err)
	}
	b.base = path.Dir(strings.ReplaceAll(opf.Name, `\`, "/"))
	for _, it := range b.pkg.Items {
		b.byID[it.ID] = it
		if f := b.find(b.base, it.Href); f != nil {
			b.mime[f] = strings.ToLower(strings.TrimSpace(it.Type))
		}
	}
	return b, b.readPages()
}

func decodeXML(data []byte, v any) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	d.Entity = xml.HTMLEntity
	d.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	return d.Decode(v)
}

// Scrambling fonts isn't a copy lock.
var epubFontScrambling = map[string]bool{
	"http://www.idpf.org/2008/embedding":   true,
	"http://ns.adobe.com/pdf/enc#RC":       true,
	"http://ns.adobe.com/pdf/enc/fonts#RC": true,
}

// checkLock looks for a store's copy lock: the files of Apple's and Readium's,
// and anything but fonts in the list of encrypted files.
func (b *epubBook) checkLock() error {
	if b.byName["meta-inf/sinf.xml"] != nil || b.byName["meta-inf/license.lcpl"] != nil {
		return ErrEPUBLocked
	}
	f := b.byName["meta-inf/encryption.xml"]
	if f == nil {
		return nil
	}
	data, err := b.markup(f)
	if err != nil {
		return err
	}
	var list struct {
		Data []struct {
			Method struct {
				Algorithm string `xml:"Algorithm,attr"`
			} `xml:"EncryptionMethod"`
		} `xml:"EncryptedData"`
	}
	if err := decodeXML(data, &list); err != nil {
		if errors.Is(err, io.EOF) {
			return nil // empty
		}
		return ErrEPUBLocked
	}
	for _, d := range list.Data {
		if !epubFontScrambling[strings.TrimSpace(d.Method.Algorithm)] {
			return ErrEPUBLocked
		}
	}
	return nil
}

func (b *epubBook) packageFile() *zip.File {
	if f := b.byName["meta-inf/container.xml"]; f != nil {
		if data, err := b.markup(f); err == nil {
			var c struct {
				Roots []struct {
					Path string `xml:"full-path,attr"`
				} `xml:"rootfiles>rootfile"`
			}
			if decodeXML(data, &c) == nil {
				for _, r := range c.Roots {
					if opf := b.find(".", r.Path); opf != nil {
						return opf
					}
				}
			}
		}
	}
	for _, f := range b.files {
		if strings.EqualFold(path.Ext(f.Name), ".opf") {
			return f
		}
	}
	return nil
}

// markup reads a package file or web page. The sizes a zip declares can lie,
// so what is read is counted.
func (b *epubBook) markup(f *zip.File) ([]byte, error) {
	limit := min(int64(epubMaxFile), b.budget)
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrEPUB, f.Name, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if errors.Is(err, zip.ErrChecksum) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, fmt.Errorf("%w: %s is damaged", ErrEPUB, f.Name)
	}
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrEPUBText // no comic has this much markup
	}
	b.budget -= int64(len(data))
	return data, nil
}

var epubScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

// find is the file a link in folder dir points to, nil when there is none.
func (b *epubBook) find(dir, href string) *zip.File {
	href = strings.TrimSpace(href)
	if href == "" || epubScheme.MatchString(href) {
		return nil
	}
	if i := strings.IndexByte(href, '#'); i >= 0 {
		href = href[:i]
	}
	raw := href
	if i := strings.IndexByte(href, '?'); i >= 0 {
		href = href[:i]
	}
	if s, err := url.PathUnescape(href); err == nil {
		href = s
	}
	for _, h := range []string{href, raw} { // raw: a name with a real % or ? in it
		name := strings.TrimPrefix(path.Join("/", dir, h), "/")
		if strings.HasPrefix(h, "/") {
			name = strings.TrimPrefix(path.Clean(h), "/")
		}
		if f := b.byName[name]; f != nil {
			return f
		}
		if f := b.byName[strings.ToLower(name)]; f != nil {
			return f
		}
	}
	return nil
}

var epubPictures = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true}

// picture reports whether f is a picture that can be a page.
func (b *epubBook) picture(f *zip.File) bool {
	if ext := strings.ToLower(path.Ext(f.Name)); epubPictures[ext] { // SpinRack's import has the same list
		return true
	}
	switch m := b.mime[f]; m {
	case "image/jpeg", "image/jpg", "image/png", "image/gif", "image/webp":
		b.types[f] = strings.Replace(m, "/jpg", "/jpeg", 1)
		return true
	}
	return false
}

func (b *epubBook) isMarkup(f *zip.File) bool {
	switch strings.ToLower(path.Ext(f.Name)) {
	case ".xhtml", ".html", ".htm", ".xml", ".svg":
		return true
	}
	m := b.mime[f]
	return strings.Contains(m, "html") || strings.Contains(m, "svg")
}

func (b *epubBook) readPages() error {
	pictures := 0
	for _, f := range b.files {
		if b.picture(f) {
			pictures++
		}
	}
	mixed := 0
	for _, ref := range b.pkg.Spine.Refs {
		f := b.find(b.base, b.byID[ref.ID].Href)
		if f == nil {
			continue
		}
		pics, letters, err := b.pagePictures(f, 0)
		if err != nil {
			return err
		}
		if _, again := b.starts[f]; !again {
			b.starts[f] = len(b.pages)
		}
		if letters > epubPageLetters*max(1, len(pics)) {
			b.letters += letters
			if len(pics) > 0 {
				mixed++
			}
			// Enough to tell, however many pictures are still to come.
			if b.letters > epubFreeLetters+epubLettersPerPicture*pictures {
				return ErrEPUBText
			}
			continue
		}
		for i, p := range pics {
			// A cover page and then the same picture as page 1.
			if n := len(b.pages); n == 0 || b.pages[n-1] != p {
				b.pages = append(b.pages, p)
			} else if i == 0 && b.starts[f] == n {
				b.starts[f] = n - 1
			}
		}
	}
	n := len(b.pages)
	switch {
	case b.letters > epubFreeLetters+epubLettersPerPicture*n,
		// Its words lie over the pictures: without them the story is lost.
		mixed > max(4, n/10),
		n == 0 && b.letters > 0:
		return ErrEPUBText
	case n == 0:
		return fmt.Errorf("%w: no pictures in it", ErrEPUB)
	}
	return nil
}

var (
	epubLink = regexp.MustCompile(`(?i)\s(?:[\w-]+:)?(?:src|href|data)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	epubURL  = regexp.MustCompile(`(?i)url\(\s*['"]?([^'")]+)['"]?\s*\)`)
)

// pagePictures lists the pictures on one page of the book, each once, and
// counts the letters a reader would see on it.
func (b *epubBook) pagePictures(f *zip.File, depth int) (pics []*zip.File, letters int, err error) {
	if b.picture(f) {
		return []*zip.File{f}, 0, nil
	}
	if !b.isMarkup(f) || depth > 2 {
		return nil, 0, nil
	}
	data, err := b.markup(f)
	if err != nil {
		return nil, 0, err
	}
	dir := path.Dir(strings.ReplaceAll(f.Name, `\`, "/"))
	seen := map[*zip.File]bool{}
	add := func(href string) error {
		to := b.find(dir, epubUnescape(href))
		if to == nil || to == f || seen[to] {
			return nil
		}
		seen[to] = true
		more, n, err := b.pagePictures(to, depth+1)
		pics, letters = append(pics, more...), letters+n
		return err
	}
	text := string(data)
	n, err := scanMarkup(text, func(name, tag string) error {
		switch name {
		case "img", "image", "object", "embed", "iframe":
			if m := epubLink.FindStringSubmatch(tag); m != nil {
				return add(m[1] + m[2])
			}
		}
		return nil
	})
	letters += n
	if err != nil || len(pics) > 0 {
		return pics, letters, err
	}
	// Some books paint the page as a background.
	for _, m := range epubURL.FindAllStringSubmatch(text, -1) {
		if to := b.find(dir, epubUnescape(m[1])); to != nil && b.picture(to) {
			if err := add(m[1]); err != nil {
				return pics, letters, err
			}
		}
	}
	return pics, letters, nil
}

func epubUnescape(s string) string {
	return strings.NewReplacer("&amp;", "&", "&#38;", "&", "&apos;", "'", "&#39;", "'", "&quot;", `"`).Replace(s)
}

// Elements whose text isn't part of the page.
var epubUnseen = map[string]bool{
	"head": true, "script": true, "style": true, "title": true, "desc": true, "nav": true,
}

// scanMarkup calls onTag for every opening tag and returns how many letters
// stand between tags. It takes markup as it comes, well-formed or not.
func scanMarkup(s string, onTag func(name, tag string) error) (letters int, err error) {
	for {
		lt := strings.IndexByte(s, '<')
		if lt < 0 {
			return letters + countLetters(s), nil
		}
		letters += countLetters(s[:lt])
		s = s[lt:]
		if strings.HasPrefix(s, "<!--") {
			end := strings.Index(s, "-->")
			if end < 0 {
				return letters, nil
			}
			s = s[end+3:]
			continue
		}
		end := tagEnd(s)
		if end < 0 {
			return letters, nil
		}
		tag := s[:end+1]
		s = s[end+1:]
		if len(tag) < 3 || tag[1] == '/' || tag[1] == '!' || tag[1] == '?' {
			continue
		}
		name := tag[1:]
		if i := strings.IndexAny(name, " \t\r\n/>"); i >= 0 {
			name = name[:i]
		}
		local := strings.ToLower(name[strings.LastIndexByte(name, ':')+1:])
		if epubUnseen[local] {
			if !strings.HasSuffix(tag, "/>") {
				if s = afterClosing(s, name); s == "" {
					return letters, nil
				}
			}
			continue
		}
		if err := onTag(local, tag); err != nil {
			return letters, err
		}
	}
}

// tagEnd is the index of the > that ends the tag s starts with; one inside
// quotes doesn't.
func tagEnd(s string) int {
	var quote byte
	for i := 1; i < len(s); i++ {
		switch c := s[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '>':
			return i
		case c == '"' || c == '\'':
			quote = c
		}
	}
	return -1
}

// afterClosing is what follows the closing tag of element name, "" when it is
// never closed.
func afterClosing(s, name string) string {
	for {
		i := strings.Index(s, "</")
		if i < 0 {
			return ""
		}
		s = s[i+2:]
		if len(s) > len(name) && strings.EqualFold(s[:len(name)], name) && strings.IndexByte(" \t\r\n>", s[len(name)]) >= 0 {
			if i = strings.IndexByte(s, '>'); i < 0 {
				return ""
			}
			return s[i+1:]
		}
	}
}

func countLetters(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '&' { // an entity, most often a space
			if end := strings.IndexByte(s[i:min(len(s), i+10)], ';'); end > 0 {
				i += end
				continue
			}
		}
		if c > ' ' && c&0xC0 != 0x80 { // not a space, nor the rest of a UTF-8 letter
			n++
		}
	}
	return n
}

// coverPicture is the picture the book names as its cover.
func (b *epubBook) coverPicture() *zip.File {
	var hrefs []string
	for _, it := range b.pkg.Items {
		if strings.Contains(" "+it.Properties+" ", " cover-image ") {
			hrefs = append(hrefs, it.Href)
		}
	}
	for _, m := range b.pkg.Metadata.Metas {
		if strings.EqualFold(m.Name, "cover") {
			hrefs = append(hrefs, b.byID[m.Content].Href, m.Content)
		}
	}
	for _, g := range b.pkg.Guide {
		if strings.EqualFold(g.Type, "cover") {
			hrefs = append(hrefs, g.Href)
		}
	}
	for _, h := range hrefs {
		if f := b.find(b.base, h); f != nil {
			if pics, _, err := b.pagePictures(f, 1); err == nil && len(pics) > 0 {
				return pics[0]
			}
		}
	}
	return nil
}

// addCover puts the cover first when no page of the book shows it. Converters
// (KCC) keep a smaller copy of page 1 as the cover, which would show twice.
func (b *epubBook) addCover() error {
	cover := b.coverPicture()
	if cover == nil {
		return nil
	}
	for _, p := range b.pages {
		if p == cover {
			return nil
		}
	}
	c, first := b.thumb(cover), b.thumb(b.pages[0])
	if c == nil || first == nil || sameArt(c, first) {
		return nil
	}
	b.pages = append([]*zip.File{cover}, b.pages...)
	for f := range b.starts {
		b.starts[f]++
	}
	return nil
}

const epubThumb = 16

// thumb is a picture's gray values at 16x16, nil when it can't be decoded.
func (b *epubBook) thumb(f *zip.File) []float64 {
	open := func() io.ReadCloser {
		rc, err := f.Open()
		if err != nil {
			return io.NopCloser(strings.NewReader(""))
		}
		return rc
	}
	rc := open()
	cfg, _, err := image.DecodeConfig(rc)
	rc.Close()
	if err != nil || float64(cfg.Width)*float64(cfg.Height) > epubMaxCoverPixels {
		return nil
	}
	rc = open()
	defer rc.Close()
	data, err := readPage(rc, f.UncompressedSize64)
	if err != nil {
		return nil
	}
	small := image.NewGray(image.Rect(0, 0, epubThumb, epubThumb))
	if err := WithPicture(data, func(img image.Image) error {
		draw.BiLinear.Scale(small, small.Rect, img, img.Bounds(), draw.Src, nil)
		return nil
	}); err != nil {
		return nil
	}
	out := make([]float64, len(small.Pix))
	for i, v := range small.Pix {
		out[i] = float64(v)
	}
	return out
}

// sameArt reports whether two thumbs show the same picture, whatever their
// brightness and contrast: how well they correlate.
func sameArt(a, b []float64) bool {
	mean := func(v []float64) (m float64) {
		for _, x := range v {
			m += x
		}
		return m / float64(len(v))
	}
	ma, mb := mean(a), mean(b)
	var ab, aa, bb float64
	for i := range a {
		x, y := a[i]-ma, b[i]-mb
		ab, aa, bb = ab+x*y, aa+x*x, bb+y*y
	}
	flat := float64(len(a)) // less than one gray level of spread
	if aa < flat || bb < flat {
		return aa < flat && bb < flat
	}
	return ab/math.Sqrt(aa*bb) > 0.8
}

func (b *epubBook) rightToLeft() bool {
	if d := strings.TrimSpace(b.pkg.Spine.Direction); d != "" && !strings.EqualFold(d, "default") {
		return strings.EqualFold(d, "rtl")
	}
	for _, m := range b.pkg.Metadata.Metas { // Kindle's way to say it
		if strings.EqualFold(m.Name, "primary-writing-mode") && strings.HasSuffix(strings.ToLower(m.Content), "-rl") {
			return true
		}
	}
	return false
}

// ownComicInfo is the ComicInfo.xml some tools put in, nil without one.
func (b *epubBook) ownComicInfo() []byte {
	for _, f := range b.files {
		if strings.EqualFold(path.Base(f.Name), "ComicInfo.xml") {
			if data, err := b.markup(f); err == nil && len(data) > 0 {
				return data
			}
		}
	}
	return nil
}

var (
	epubRoles = map[string]string{
		"aut": "writer", "art": "artist", "ill": "artist", "pbd": "artist",
		"clr": "colorist", "cov": "cover", "edt": "editor",
	}
	epubSubjectCode = regexp.MustCompile(`^[A-Z]{3}\d{6}$`)
	epubDate        = regexp.MustCompile(`^(\d{4})(?:-(\d{2}))?`)
	epubTags        = regexp.MustCompile(`<[^>]*>`)
)

// comicInfo is what the package file says about the book, as a ComicInfo.xml:
// the one form the rest of the server reads.
func (b *epubBook) comicInfo() []byte {
	md := &b.pkg.Metadata
	var info struct {
		XMLName     xml.Name `xml:"ComicInfo"`
		Title       string   `xml:",omitempty"`
		Series      string   `xml:",omitempty"`
		Number      string   `xml:",omitempty"`
		Writer      string   `xml:",omitempty"`
		Penciller   string   `xml:",omitempty"`
		Colorist    string   `xml:",omitempty"`
		CoverArtist string   `xml:",omitempty"`
		Editor      string   `xml:",omitempty"`
		Publisher   string   `xml:",omitempty"`
		Genre       string   `xml:",omitempty"`
		Year        int      `xml:",omitempty"`
		Month       int      `xml:",omitempty"`
		Summary     string   `xml:",omitempty"`
	}
	info.Series, info.Number = b.series()
	for _, t := range md.Titles {
		if t = cleanText(t); t != "" {
			// "Saga, Vol. 2" says nothing that series and number don't.
			if info.Series == "" || !strings.HasPrefix(strings.ToLower(t), strings.ToLower(info.Series)) {
				info.Title = t
			}
			break
		}
	}
	people := map[string][]string{}
	for i, c := range append(md.Creators[:len(md.Creators):len(md.Creators)], md.Contributors...) {
		code := strings.ToLower(strings.TrimSpace(c.Role))
		for _, m := range md.Metas {
			if c.ID != "" && m.Refines == "#"+c.ID && m.Property == "role" {
				code = strings.ToLower(strings.TrimSpace(m.Text))
			}
		}
		role := epubRoles[code]
		if role == "" && i < len(md.Creators) {
			role = "writer"
		}
		// A comma would split one name into two.
		if name := strings.ReplaceAll(cleanText(c.Name), ",", ""); name != "" && role != "" {
			people[role] = append(people[role], name)
		}
	}
	info.Writer = strings.Join(people["writer"], ", ")
	info.Penciller = strings.Join(people["artist"], ", ")
	info.Colorist = strings.Join(people["colorist"], ", ")
	info.CoverArtist = strings.Join(people["cover"], ", ")
	info.Editor = strings.Join(people["editor"], ", ")
	info.Publisher = cleanText(md.Publisher)
	info.Summary = cleanText(md.Description)
	var genres []string
	for _, s := range md.Subjects {
		// "COMICS & GRAPHIC NOVELS / Manga / Fantasy" is about Fantasy.
		parts := strings.Split(cleanText(s), " / ")
		g := strings.ReplaceAll(strings.TrimSpace(parts[len(parts)-1]), ",", "")
		if g != "" && !strings.EqualFold(g, "general") && !epubSubjectCode.MatchString(g) {
			genres = append(genres, g)
		}
	}
	info.Genre = strings.Join(genres, ", ")
	for _, d := range md.Dates {
		m := epubDate.FindStringSubmatch(strings.TrimSpace(d.Text))
		if m == nil || strings.EqualFold(d.Event, "modification") {
			continue
		}
		if y, _ := strconv.Atoi(m[1]); y > 1800 && y < 2200 { // calibre writes 0101 for "unknown"
			info.Year = y
			if mo, _ := strconv.Atoi(m[2]); mo >= 1 && mo <= 12 {
				info.Month = mo
			}
			break
		}
	}
	out, err := xml.Marshal(info)
	if err != nil {
		return nil
	}
	return out
}

// series is the series the book says it belongs to, and its number there:
// calibre's way (also common in stores' files), then ePUB 3's.
func (b *epubBook) series() (name, number string) {
	metas := b.pkg.Metadata.Metas
	for _, m := range metas {
		switch {
		case m.Name == "calibre:series":
			name = cleanText(m.Content)
		case m.Name == "calibre:series_index":
			number = plainNumber(m.Content)
		}
	}
	if name != "" {
		return name, number
	}
	for _, m := range metas {
		if m.Property != "belongs-to-collection" || m.Refines != "" {
			continue
		}
		kind, number := "", ""
		for _, r := range metas {
			if m.ID != "" && r.Refines == "#"+m.ID {
				switch r.Property {
				case "collection-type":
					kind = strings.TrimSpace(r.Text)
				case "group-position":
					number = plainNumber(r.Text)
				}
			}
		}
		if name := cleanText(m.Text); name != "" && kind != "set" {
			return name, number
		}
	}
	return "", ""
}

// plainNumber turns "1.0" into "1"; "" for what isn't a number.
func plainNumber(s string) string {
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || n < 0 || n > 1e6 {
		return ""
	}
	return strconv.FormatFloat(n, 'f', -1, 64)
}

// cleanText drops markup (descriptions often have some) and line breaks.
func cleanText(s string) string {
	s = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&", "&nbsp;", " ").Replace(epubTags.ReplaceAllString(s, " "))
	return strings.Join(strings.FieldsFunc(epubTags.ReplaceAllString(s, " "), unicode.IsSpace), " ")
}

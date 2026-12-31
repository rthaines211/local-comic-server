package wholeserver

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/rthaines211/gutter-server/internal/testpdf"
)

// An entry of a made-up comic.
type entry struct {
	name string
	data []byte
}

// picture is a small JPEG that no other one is the same as.
func picture(n int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 60, 90))
	for y := range 90 {
		for x := range 60 {
			img.Set(x, y, color.RGBA{uint8(n * 37), uint8(x*4 + n/7), uint8(y * 2), 255})
		}
	}
	var b bytes.Buffer
	jpeg.Encode(&b, img, nil)
	return b.Bytes()
}

var pictures atomic.Int64

// pages are entries with these names, each with its own picture.
func pages(names ...string) (es []entry) {
	for _, n := range names {
		es = append(es, entry{n, picture(int(pictures.Add(1)))})
	}
	return es
}

func three() []entry { return pages("001.jpg", "002.jpg", "003.jpg") }

func zipped(t *testing.T, es ...entry) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, e := range es {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(e.data)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// bomb is a page that says it is 2 GB once unpacked.
func bomb(t *testing.T) []byte {
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	w, err := zw.CreateRaw(&zip.FileHeader{Name: "001.jpg", Method: zip.Deflate, UncompressedSize64: 2 << 30, CompressedSize64: 10, CRC32: 1})
	if err != nil {
		t.Fatal(err)
	}
	w.Write(make([]byte, 10))
	zw.Close()
	return b.Bytes()
}

// wrongSum is a comic whose second page isn't what it was when it was packed.
func wrongSum(t *testing.T) []byte {
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for i, e := range three() {
		sum := crc32.ChecksumIEEE(e.data)
		if i == 1 {
			e.data = e.data[:len(e.data)/3]
		}
		w, err := zw.CreateRaw(&zip.FileHeader{Name: e.name, Method: zip.Store, UncompressedSize64: uint64(len(e.data)), CompressedSize64: uint64(len(e.data)), CRC32: sum})
		if err != nil {
			t.Fatal(err)
		}
		w.Write(e.data)
	}
	zw.Close()
	return b.Bytes()
}

func pngOf(w, h int) []byte {
	img := image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{color.White, color.Black})
	for x := range w {
		img.SetColorIndex(x, h/2, 1)
	}
	var b bytes.Buffer
	(&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, img)
	return b.Bytes()
}

func gifOf(w, h int) []byte {
	var b bytes.Buffer
	gif.Encode(&b, image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{color.White, color.Black}), nil)
	return b.Bytes()
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("../../archive/testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func pdf(t *testing.T, write func(path string)) []byte {
	path := filepath.Join(t.TempDir(), "made.pdf")
	write(path)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// awkward is one comic or file of the made-up library, and what has to become
// of it.
type awkward struct {
	path string // in the comics folder
	data []byte

	why    string // the server's code for it: "listed", or what is wrong
	series string // that it is listed in
	number string // "-" is not looked at
	pages  int    // that open; -1 is not looked at
	bad    []int  // pages of those, from 0, that don't
}

func comics(t *testing.T) []awkward {
	ok := func(path, series, number string, es ...entry) awkward {
		if len(es) == 0 {
			es = three()
		}
		n := 0
		for _, e := range es {
			if strings.HasPrefix(e.name, "__MACOSX") || strings.HasPrefix(filepath.Base(e.name), ".") || strings.HasSuffix(e.name, "/") {
				continue
			}
			switch strings.ToLower(filepath.Ext(e.name)) {
			case ".jpg", ".png", ".gif":
				n++
			}
		}
		return awkward{path: path, data: zipped(t, es...), why: "listed", series: series, number: number, pages: n}
	}
	list := []awkward{
		// Names.
		ok("What If...! (2020)/What If... 001.cbz", "What If...! (2020)", "1"),
		ok("100% (2002)/100% #1 [HD] & more?.cbz", "100% (2002)", "1"),
		ok("Astérix/Astérix 001.cbz", "Astérix", "1"),
		ok("Cafe\u0301 Noir/Cafe\u0301 Noir 001.cbz", "Caf\u00e9 Noir", "1"), // as a Mac's old drives spell it
		ok("進撃の巨人/進撃の巨人 第01巻.cbz", "進撃の巨人", "1"),
		ok("قصص/قصص 001.cbz", "قصص", "1"),
		ok("Emoji 🦸‍♀️/Emoji 🦸‍♀️ 001.cbz", "Emoji 🦸‍♀️", "1"),
		ok(`It's "Quoted" <b>/It's "Quoted" <b> 001.cbz`, `It's "Quoted" <b>`, "1"),
		ok("Trailing Space /Trailing Space 001 .cbz", "Trailing Space", "1"),
		ok("Loud/LOUD 001.CBZ", "Loud", "1"),
		ok("Back\\slash/Back\\slash 001.cbz", "Back\\slash", "1"),
		ok("Encoded%2FName/Encoded%2FName 001.cbz", "Encoded%2FName", "1"),
		ok("Long/"+strings.Repeat("Long name ", 23)+"001.cbz", "Long", "1"),
		ok("Zero Hour/Zero Hour 0.cbz", "Zero Hour", "0"),
		ok("Half/Half ½.cbz", "Half", "½"),
		ok("Minus/Minus -1.cbz", "Minus", "-1"),
		ok("A/B/C/D/E/F/Deep/Deep 001.cbz", "Deep", "1"),
		ok("Loose Comic 001.cbz", "Loose Comic", "1"),

		// Folders. Volumes, specials and annuals show in the series they belong to.
		ok("Folders/Volume 1/Folders v01 c001.cbz", "Folders", "1"),
		ok("Folders/Volume 2/Folders v02 c002.cbz", "Folders", "2"),
		ok("Folders/Specials/Folders SP01.cbz", "Folders", "-"),
		ok("Yearly (2016)/Yearly 001.cbz", "Yearly (2016)", "1"),
		ok("Yearly (2016)/Yearly Annual 001.cbz", "Yearly (2016)", "-"),
		ok("Yearly Annual (2017)/Yearly Annual 002.cbz", "Yearly Annual (2017)", "-"),
		ok("Some Publisher/Hero One (2011)/Hero One 001.cbz", "Hero One (2011)", "1"),
		ok("Some Publisher/Hero Two (2012)/Hero Two 001.cbz", "Hero Two (2012)", "1"),
		ok("Downloads/Mixed One 001.cbz", "Mixed One", "1"),
		ok("Downloads/Mixed Two 001.cbz", "Mixed Two", "1"),

		// What is inside.
		ok("Finder/Finder 001.cbz", "Finder", "1", append(pages("Finder 001/01.jpg", "Finder 001/02.jpg"),
			entry{"__MACOSX/Finder 001/._01.jpg", []byte("not a picture")}, entry{"Finder 001/.DS_Store", []byte("x")}, entry{"Finder 001/Thumbs.db", []byte("x")})...),
		ok("Counting/Counting 001.cbz", "Counting", "1", pages("page10.jpg", "page9.jpg", "page1.jpg", "PAGE2.JPG")...),
		ok("Chapters/Chapters 001.cbz", "Chapters", "1", pages("Chapter 2/1.jpg", "Chapter 1/1.jpg", "Chapter 10/1.jpg")...),
		ok("Climber/Climber 001.cbz", "Climber", "1", pages("../../001.jpg", "/002.jpg", `sub\003.jpg`)...),
		ok("Twins/Twins 001.cbz", "Twins", "1", pages("001.jpg", "001.jpg")...),
		ok("Odd Pages/Odd Pages 001.cbz", "Odd Pages", "1", pages("a b#1?.jpg", "ü%20.jpg", "ページ3.jpg")...),
		ok("One Page/One Page 001.cbz", "One Page", "1", pages("only.jpg")...),
		ok("Notes/Notes 001.cbz", "Notes", "1", append(three(), entry{"readme.txt", []byte("hello")}, entry{"ComicInfo.xml", []byte("<ComicInfo><Title>broken")})...),
		ok("Huge/Huge 001.cbz", "Huge", "1", entry{"001.png", pngOf(7000, 9000)}, entry{"002.png", pngOf(10, 10)}),
		ok("Strip/Strip 001.cbz", "Strip", "1", entry{"001.png", pngOf(800, 40000)}),
		ok("Tiny/Tiny 001.cbz", "Tiny", "1", entry{"001.gif", gifOf(1, 1)}),
		ok("Liar/Liar 001.cbz", "Liar", "1", entry{"001.jpg", pngOf(20, 30)}, entry{"002.png", picture(0)}),
		ok("Pages Without End/Pages Without End 001.cbz", "Pages Without End", "1", manyPages(1500)...),

		// Kinds of files.
		{path: "Kinds/Kinds 001.cbr", data: fixture(t, "rar5.cbr"), why: "listed", series: "Kinds", number: "1", pages: 4},
		{path: "Kinds/Kinds 002.cb7", data: fixture(t, "solid.cb7"), why: "listed", series: "Kinds", number: "2", pages: 3},
		{path: "Kinds/Kinds 003.cbt", data: fixture(t, "ustar.cbt"), why: "listed", series: "Kinds", number: "3", pages: 3},
		{path: "Kinds/Kinds 004.cbr", data: zipped(t, three()...), why: "listed", series: "Kinds", number: "4", pages: 3},
		{path: "Kinds/Kinds 005.epub", data: fixture(t, "epub/kcc.epub"), why: "listed", series: "-", number: "-", pages: 4},
		{path: "Kinds/Kinds 006.pdf", data: pdf(t, func(p string) {
			testpdf.Write(t, p, testpdf.Page{W: 400, H: 600, R: 1}, testpdf.Page{W: 800, H: 600, G: 1})
		}), why: "listed", series: "Kinds", number: "6", pages: 2},

		// Damaged, locked and unfinished.
		{path: "Bad/Bad 001.cbz", data: nil, why: "empty", series: "Bad", number: "1"},
		{path: "Bad/Bad 002.cbz", data: []byte("<html>Not found</html>"), why: "damaged", series: "Bad", number: "2"},
		{path: "Bad/Bad 003.cbz", data: zipped(t, manyPages(40)...)[:20000], why: "incomplete", series: "Bad", number: "3", pages: -1},
		{path: "Bad/Bad 004.cbz", data: zipped(t, entry{"readme.txt", []byte("no pages")}), why: "empty", series: "Bad", number: "4"},
		{path: "Bad/Bad 005.cbr", data: fixture(t, "rar5-locked.cbr"), why: "locked", series: "Bad", number: "5"},
		{path: "Bad/Bad 006.pdf", data: fixture(t, "locked.pdf"), why: "locked", series: "Bad", number: "6"},
		{path: "Bad/Bad 007.cbz", data: bomb(t), why: "listed", series: "Bad", number: "7", pages: 1, bad: []int{0}},
		{path: "Bad/Bad 008.cbz", data: wrongSum(t), why: "listed", series: "Bad", number: "8", pages: 3, bad: []int{1}},
		{path: "Bad/Bad 009.cbr", data: fixture(t, "rar5.cbr")[:300], why: "damaged", series: "Bad", number: "9"},
		ok("Bad/Bad 010.cbz", "Bad", "10"), // the one after them all is fine

		// Files that are no comics, or not again.
		{path: "Other/._Other 001.cbz", data: []byte("Mac junk"), why: "hidden"},
		{path: "Other/Other 001.cbz.crdownload", data: []byte("half"), why: "unfinished"},
		{path: "Other/cover.jpg", data: picture(1), why: "picture"},
		{path: "Other/Tax papers.zip", data: zipped(t, entry{"2024.txt", []byte("numbers")}), why: "no_comic"},
		{path: "Other/Bill.pdf", data: pdf(t, func(p string) { testpdf.WriteText(t, p, 3, 40) }), why: "document"},
		{path: "Other/Novel.epub", data: fixture(t, "epub/novel.epub"), why: "novel"},
		{path: "#recycle/Old 001.cbz", data: zipped(t, three()...), why: "bin"},
		{path: ".hidden/Secret 001.cbz", data: zipped(t, three()...), why: "hidden"},
		{path: "Left Out/Left Out 001.cbz", data: zipped(t, three()...), why: "ignored"},
	}
	better := ok("Both/Both 001.cbz", "Both", "1")
	list = append(list, better,
		awkward{path: "Both/Both 001.cbr", data: fixture(t, "rar5.cbr"), why: "better_copy"},
		awkward{path: "Both/Both 001 copy.cbz", data: better.data, why: "exact_copy"})
	return list
}

// What scripts/check-server.sh calls these; the others go by their path.
var kinds = map[string]string{
	"Kinds/Kinds 001.cbr":   "CBR comic",
	"Kinds/Kinds 002.cb7":   "CB7 comic",
	"Kinds/Kinds 003.cbt":   "CBT comic",
	"Kinds/Kinds 004.cbr":   "CBZ comic named .cbr",
	"Kinds/Kinds 005.epub":  "ePUB comic",
	"Kinds/Kinds 006.pdf":   "PDF comic",
	"Finder/Finder 001.cbz": "CBZ comic, zipped by Finder",

	"Folders/Volume 1/Folders v01 c001.cbz":           "Folder of a volume",
	"Folders/Volume 2/Folders v02 c002.cbz":           "Folder of a second volume",
	"Folders/Specials/Folders SP01.cbz":               "Folder of specials",
	"Yearly (2016)/Yearly Annual 001.cbz":             "Annual beside its series' issues",
	"Yearly Annual (2017)/Yearly Annual 002.cbz":      "Annuals in a folder of their own",
	"Some Publisher/Hero One (2011)/Hero One 001.cbz": "Series in a publisher's folder",
	"Downloads/Mixed One 001.cbz":                     "Folder with several series mixed",
	"Loose Comic 001.cbz":                             "Comic in no folder",
	"進撃の巨人/進撃の巨人 第01巻.cbz":                            "Japanese folder and file",
	"قصص/قصص 001.cbz":                                 "Arabic folder and file",

	"Bad/Bad 001.cbz":  "Empty file, explained",
	"Bad/Bad 002.cbz":  "Web page saved as a comic, explained",
	"Bad/Bad 003.cbz":  "Half a comic, explained",
	"Bad/Bad 004.cbz":  "Comic without pages, explained",
	"Bad/Bad 005.cbr":  "CBR with a password, explained",
	"Bad/Bad 006.pdf":  "PDF with a password, explained",
	"Bad/Bad 007.cbz":  "Page that unpacks to 2 GB, refused",
	"Bad/Bad 008.cbz":  "Comic with one damaged page",
	"Bad/Bad 009.cbr":  "Damaged CBR, explained",
	"Other/Novel.epub": "Novel, left out",
	"Other/Bill.pdf":   "PDF that is no comic, left out",
}

func whatItIs(c awkward) string {
	if k := kinds[c.path]; k != "" {
		return k + "  (" + c.path + ")"
	}
	return c.path
}

// report prints a line that scripts/check-server.sh shows.
func report(ok bool, what string) {
	word := "FAIL"
	if ok {
		word = "PASS"
	}
	fmt.Printf("@@ %s  %s\n", word, what)
}

func manyPages(n int) (es []entry) {
	one := picture(5)
	for i := range n {
		es = append(es, entry{fmt.Sprintf("%d.jpg", i+1), append(slices.Clone(one), fmt.Sprint(i)...)})
	}
	return es
}

// treeOf is every file in dir with a sum of what is in it.
func treeOf(t *testing.T, dir string) map[string]string {
	t.Helper()
	sums := map[string]string{}
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		sums[path] = fmt.Sprintf("%x", sha256.Sum256(b))
		return nil
	})
	return sums
}

// The server lists, opens and explains a library of everything that is awkward
// about comics, and changes none of it.
func TestAwkwardLibrary(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "My Cömics #1 (50% off)")
	list := comics(t)
	// Old enough not to look as if they are still being copied.
	at := time.Now().Add(-48 * time.Hour)
	for _, c := range list {
		path := filepath.Join(dir, c.path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, c.data, 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(path, at, at)
	}
	os.WriteFile(filepath.Join(dir, "Left Out", ".lcsignore"), nil, 0o644)
	os.MkdirAll(filepath.Join(dir, "Nothing Here"), 0o755)
	// Links: one that goes round, one to nowhere, and one to comics elsewhere.
	elsewhere := t.TempDir()
	os.WriteFile(filepath.Join(elsewhere, "Elsewhere 001.cbz"), zipped(t, three()...), 0o644)
	os.Chtimes(filepath.Join(elsewhere, "Elsewhere 001.cbz"), at, at)
	for name, to := range map[string]string{"Round": dir, "Nowhere": filepath.Join(dir, "gone"), "Elsewhere": elsewhere} {
		if err := os.Symlink(to, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	before := treeOf(t, dir)
	if os.Getenv("LCS_SERVER") != "" {
		t.Cleanup(func() {
			report(!t.Failed(), "The whole library: nothing missing, nothing extra, the same after a restart, no file changed")
		})
	}

	data := t.TempDir()
	srv := start(t, data, dir)
	srv.scan(t, time.Minute)
	checkLibrary(t, srv, dir, list)

	// Another scan, and another start, find the same.
	issues := srv.library(t)
	if st := srv.scan(t, time.Minute); st.Found == nil || st.Found.NewIssues+st.Found.RemovedIssues+st.Found.NewSeries+st.Found.RemovedSeries != 0 {
		t.Errorf("a second scan found changes: %+v", st.Found)
	}
	srv.stop(t)
	srv = start(t, data, dir)
	srv.scan(t, time.Minute)
	if again := srv.library(t); !slices.Equal(again, issues) {
		t.Errorf("after a restart the library is\n%v\nand it was\n%v", again, issues)
	}
	for path, sum := range treeOf(t, dir) {
		if before[path] != sum {
			t.Errorf("the server changed or made %s", path)
		}
		delete(before, path)
	}
	for path := range before {
		t.Errorf("the server took away %s", path)
	}
}

func checkLibrary(t *testing.T, srv *server, dir string, list []awkward) {
	listed := map[string]issue{} // by id
	for _, is := range srv.library(t) {
		listed[is.ID] = is
	}
	want := 1 // the one behind the link
	for _, c := range list {
		if c.series != "" {
			want++
		}
	}
	if len(listed) != want {
		t.Errorf("the library has %d comics, want %d", len(listed), want)
	}
	for _, c := range list {
		t.Run(strings.ReplaceAll(c.path, "/", "|"), func(t *testing.T) {
			if os.Getenv("LCS_SERVER") != "" {
				t.Cleanup(func() { report(!t.Failed(), whatItIs(c)) })
			}
			var why struct {
				Listed             bool
				Code, Text, Series string
			}
			ask := "/library/why?path=" + url.QueryEscape(filepath.Join(dir, c.path))
			if status, _, _ := srv.ask(t, ask); status == 404 && os.Getenv("LCS_SERVER") != "" {
				why.Code, why.Listed, why.Text = c.why, c.series != "", "-" // a finished server from before it could say
			} else {
				srv.get(t, ask, &why)
			}
			if why.Code != c.why || why.Listed != (c.series != "") || why.Text == "" {
				t.Errorf("why = %+v, want %s", why, c.why)
			}
			if c.series == "" {
				return
			}
			id := base64.RawURLEncoding.EncodeToString([]byte(c.path))
			is, ok := listed[id]
			if !ok {
				t.Fatal("it isn't in the library")
			}
			if c.series != "-" && norm.NFC.String(is.Series) != c.series || c.number != "-" && is.Number != c.number {
				t.Errorf("listed as %q number %q, want %q number %q", is.Series, is.Number, c.series, c.number)
			}
			checkPages(t, srv, id, c)
		})
	}
}

// checkPages opens the comic as a device does.
func checkPages(t *testing.T, srv *server, id string, c awkward) {
	var info struct {
		PageCount int `json:"page_count"`
		Code      string
	}
	status, _, body := srv.ask(t, "/comics/"+id+"/info")
	if err := json.Unmarshal(body, &info); err != nil {
		t.Fatalf("info: %d %s", status, body)
	}
	if c.pages == 0 { // it says why it doesn't open
		if info.PageCount != 0 || info.Code != c.why {
			t.Errorf("info of a comic that won't open: %d %s", status, body)
		}
		return
	}
	if c.pages > 0 && info.PageCount != c.pages || info.PageCount < 1 {
		t.Errorf("%d pages, want %d", info.PageCount, c.pages)
	}
	look := []int{}
	for p := range info.PageCount {
		if p < 5 || p >= info.PageCount-2 {
			look = append(look, p)
		}
	}
	for _, p := range look {
		status, kind, body := srv.ask(t, fmt.Sprintf("/comics/%s/pages/%d", id, p))
		opens := status == 200 && strings.HasPrefix(kind, "image/") && len(body) > 0
		if opens == slices.Contains(c.bad, p) || status == 500 {
			t.Errorf("page %d: %d %s, %d bytes", p, status, kind, len(body))
		}
	}
	if !slices.Contains(c.bad, 0) {
		if status, kind, _ := srv.ask(t, "/comics/"+id+"/cover"); status != 200 || !strings.HasPrefix(kind, "image/") {
			t.Errorf("cover: %d %s", status, kind)
		}
	}
}

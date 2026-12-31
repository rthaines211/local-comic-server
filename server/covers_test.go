package server

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

// writeZipOf writes a comic with these files.
func writeZipOf(t *testing.T, path string, files ...any) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for i := 0; i < len(files); i += 2 {
		w, _ := zw.Create(files[i].(string))
		w.Write(files[i+1].([]byte))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeInfoZip(t *testing.T, path, info string, names ...string) {
	t.Helper()
	files := []any{"ComicInfo.xml", []byte(info)}
	for _, n := range names {
		files = append(files, n, []byte(n))
	}
	writeZipOf(t, path, files...)
}

// picture is a page with one color in each of its columns, all as wide.
func picture(t *testing.T, w, h int, columns ...color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := range w {
		c := columns[x*len(columns)/w]
		for y := range h {
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

var (
	red   = color.RGBA{220, 30, 30, 255}
	blue  = color.RGBA{30, 30, 220, 255}
	green = color.RGBA{30, 180, 30, 255}
)

// shows tells which of the colors is in the middle of a picture, and its size.
func shows(t *testing.T, data []byte) string {
	t.Helper()
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("not a picture: %v", err)
	}
	b := img.Bounds()
	r, g, bl, _ := img.At(b.Dx()/2, b.Dy()/2).RGBA()
	name := "red"
	if g > r && g > bl {
		name = "green"
	} else if bl > r {
		name = "blue"
	}
	return fmt.Sprintf("%s %dx%d", name, b.Dx(), b.Dy())
}

func wantCover(t *testing.T, srv *Server, url, want string) {
	t.Helper()
	rec := get(srv.NewRouter(), url)
	if rec.Code != 200 {
		t.Errorf("%s: %d %s", url, rec.Code, rec.Body)
	} else if got := shows(t, rec.Body.Bytes()); got != want {
		t.Errorf("%s: %s, want %s", url, got, want)
	}
}

func coverServer(t *testing.T) (srv *Server, root string) {
	srv = newTestServer(t)
	srv.CoverDir = t.TempDir()
	return srv, srv.ComicDirs[0]
}

// keeper is a CoverKeeper that only works when told to.
func keeper(t *testing.T, srv *Server) *CoverKeeper {
	was := coverPause
	coverPause = 0
	t.Cleanup(func() { coverPause = was })
	k := &CoverKeeper{s: srv, scanning: func() bool { return false }, wake: make(chan struct{}, 1), gaveUp: map[string]string{}}
	srv.Covers = k
	return k
}

func TestCoverSizes(t *testing.T) {
	srv, root := coverServer(t)
	for name, c := range map[string]struct {
		w, h int
		want string
	}{
		"big":   {1400, 2100, "red 700x1050"},
		"small": {400, 600, "red 400x600"},
		"strip": {800, 6000, "red 700x1050"},
	} {
		writeZipOf(t, filepath.Join(root, name, "1.cbz"), "1.jpg", picture(t, c.w, c.h, red))
		wantCover(t, srv, "/comics/"+pathToID(name+"/1.cbz")+"/cover", c.want)
	}
}

func TestWraparoundCover(t *testing.T) {
	srv, root := coverServer(t)
	page := picture(t, 660, 1000, green)
	wrap := picture(t, 1400, 1000, blue, red) // back and front, and a spine
	manga := []byte(`<ComicInfo><Manga>YesAndRightToLeft</Manga></ComicInfo>`)
	for name, c := range map[string]struct {
		files []any
		want  string
	}{
		"left to right": {[]any{"1.jpg", wrap, "2.jpg", page, "3.jpg", page}, "red 660x1000"},
		"right to left": {[]any{"1.jpg", wrap, "2.jpg", page, "ComicInfo.xml", manga}, "blue 660x1000"},
		"with a spread": {[]any{"1.jpg", wrap, "2.jpg", wrap, "3.jpg", page}, "red 660x1000"},
		// A book of wide pages keeps its cover.
		"wide book": {[]any{"1.jpg", picture(t, 1400, 1000, red), "2.jpg", wrap, "3.jpg", wrap, "4.jpg", page}, "red 700x500"},
		"one page":  {[]any{"1.jpg", picture(t, 1400, 1000, red)}, "red 700x500"},
	} {
		writeZipOf(t, filepath.Join(root, name, "1.cbz"), c.files...)
		wantCover(t, srv, "/comics/"+pathToID(name+"/1.cbz")+"/cover", c.want)
	}
	mustScan(t, srv, root)
	wantCover(t, srv, "/library/left-to-right/cover", "red 660x1000")
}

func TestCoverFromTheNextGoodPageOrComic(t *testing.T) {
	srv, root := coverServer(t)
	page := picture(t, 700, 1000, green)
	cut := picture(t, 700, 1000, red)
	cut = cut[:len(cut)/3]
	writeZipOf(t, filepath.Join(root, "Page", "1.cbz"), "1.jpg", cut, "2.jpg", page)
	writeZipOf(t, filepath.Join(root, "Comic", "2.cbz"), "1.jpg", page)
	bad := filepath.Join(root, "Comic", "1.cbz")
	os.WriteFile(bad, []byte("not a comic"), 0o644)
	writeZipOf(t, filepath.Join(root, "None", "1.cbz"), "1.txt", []byte("no picture"))
	os.MkdirAll(filepath.Join(root, "AllBad"), 0o755)
	for _, n := range []string{"1.cbz", "2.cbr", "3.cbz"} {
		os.WriteFile(filepath.Join(root, "AllBad", n), []byte("not a comic"), 0o644)
	}
	// Three bad ones in front of a good one, as in a real library.
	for i := range 3 {
		os.MkdirAll(filepath.Join(root, "Fourth"), 0o755)
		os.WriteFile(filepath.Join(root, "Fourth", fmt.Sprintf("%03d.cbz", i+1)), []byte("not a comic"), 0o644)
	}
	writeZipOf(t, filepath.Join(root, "Fourth", "004.cbz"), "1.jpg", page)
	mustScan(t, srv, root)
	k := keeper(t, srv)
	wantCover(t, srv, "/library/fourth/cover", "green 700x1000")
	wantCover(t, srv, "/comics/"+pathToID("Page/1.cbz")+"/cover", "green 700x1000")
	wantCover(t, srv, "/library/page/cover", "green 700x1000")
	for range 2 { // asked for before the keeper gets there, and after
		wantCover(t, srv, "/library/comic/cover", "green 700x1000")
		os.Remove(k.file("series_comic.jpg"))
		k.makeSeries()
	}
	for id, code := range map[string]string{"none": archive.Empty, "allbad": archive.Damaged} {
		for range 2 {
			rec := get(srv.NewRouter(), "/library/"+id+"/cover")
			if rec.Code != 404 || !strings.Contains(rec.Body.String(), `"code":"`+code+`"`) {
				t.Errorf("%s: %d %s, want 404 and %s", id, rec.Code, rec.Body, code)
			}
			k.makeSeries()
		}
	}

	// A good copy takes over, and devices hear of it.
	srv.Store.DB().Exec(`UPDATE series SET updated_at = '2020-01-01 00:00:00'`)
	writeZipOf(t, bad, "1.jpg", picture(t, 700, 1000, blue))
	mustScan(t, srv, root)
	srv.Store.DB().Exec(`UPDATE series SET updated_at = '2020-01-01 00:00:00'`)
	k.makeSeries()
	wantCover(t, srv, "/library/comic/cover", "blue 700x1000")
	for id, fresh := range map[string]bool{"comic": true, "page": false} {
		if sr, _ := srv.Store.GetSeries(id); (sr.UpdatedAt.Year() > 2020) != fresh {
			t.Errorf("%s: updated %v", id, sr.UpdatedAt)
		}
	}
}

// The next comic is no stand-in for one whose drive is away.
func TestNoStandInForAComicThatIsAway(t *testing.T) {
	srv, root := coverServer(t)
	writeZipOf(t, filepath.Join(root, "S", "1.cbz"), "1.jpg", picture(t, 700, 1000, red))
	writeZipOf(t, filepath.Join(root, "S", "2.cbz"), "1.jpg", picture(t, 700, 1000, green))
	mustScan(t, srv, root)
	os.Remove(filepath.Join(srv.CoverDir, "series_s.jpg"))
	os.Rename(filepath.Join(root, "S", "1.cbz"), filepath.Join(root, "1.away"))
	k := keeper(t, srv)
	k.makeSeries()
	if _, ok := noteOf(k.file("series_s.jpg")); ok {
		t.Error("made a cover from another comic")
	}
	os.Rename(filepath.Join(root, "1.away"), filepath.Join(root, "S", "1.cbz"))
	k.makeSeries()
	wantCover(t, srv, "/library/s/cover", "red 700x1000")
}

// Covers of an older version are shown at once and made again behind it.
func TestOldCoversAreMadeAgain(t *testing.T) {
	srv, root := coverServer(t)
	for _, n := range []string{"A", "B"} {
		writeZipOf(t, filepath.Join(root, n, "1.cbz"), "1.jpg", picture(t, 1400, 2000, green))
	}
	mustScan(t, srv, root)
	small := picture(t, 300, 428, red)
	id := pathToID("A/1.cbz")
	for _, n := range []string{"series_a", "series_b", "comic_" + id} {
		os.WriteFile(filepath.Join(srv.CoverDir, n+".jpg"), small, 0o644)
	}
	srv.Store.DB().Exec(`UPDATE series SET updated_at = '2020-01-01 00:00:00'`)
	k := keeper(t, srv)
	for _, url := range []string{"/library/a/cover", "/comics/" + id + "/cover"} {
		wantCover(t, srv, url, "red 300x428")
		if c := get(srv.NewRouter(), url).Header().Get("Cache-Control"); c != "no-cache" {
			t.Errorf("%s: %s, so a device keeps the old one", url, c)
		}
	}
	k.makeAsked()
	k.makeSeries()
	for _, url := range []string{"/library/a/cover", "/library/b/cover", "/comics/" + id + "/cover"} {
		wantCover(t, srv, url, "green 700x1000")
		if c := get(srv.NewRouter(), url).Header().Get("Cache-Control"); c == "no-cache" {
			t.Errorf("%s: still out of date", url)
		}
	}
	if sr, _ := srv.Store.GetSeries("a"); sr.UpdatedAt.Year() == 2020 {
		t.Error("devices keep the old cover")
	}

	// Once is enough.
	was, _ := os.Stat(k.file("series_a.jpg"))
	k.makeSeries()
	if is, _ := os.Stat(k.file("series_a.jpg")); !is.ModTime().Equal(was.ModTime()) {
		t.Error("made twice")
	}
}

func TestCoverKeeperGivesWayToAScan(t *testing.T) {
	srv, root := coverServer(t)
	writeZipOf(t, filepath.Join(root, "A", "1.cbz"), "1.jpg", picture(t, 700, 1000, green))
	mustScan(t, srv, root)
	os.Remove(filepath.Join(srv.CoverDir, "series_a.jpg"))
	var scanning atomic.Bool
	scanning.Store(true)
	k := StartCoverKeeper(srv, scanning.Load)
	time.Sleep(50 * time.Millisecond)
	if _, ok := noteOf(k.file("series_a.jpg")); ok {
		t.Error("made during a scan")
	}
	scanning.Store(false)
	k.Wake()
	for range 100 {
		if _, ok := noteOf(k.file("series_a.jpg")); ok {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("never made")
}

func TestPicturesGoWithTheirComic(t *testing.T) {
	srv, root := coverServer(t)
	page := picture(t, 700, 1000, green)
	for _, p := range []string{"Stays/1.cbz", "Goes/1.cbz", "Part/1.cbz", "Part/2.cbz", "Élan/1.cbz"} {
		writeZipOf(t, filepath.Join(root, p), "1.jpg", page)
	}
	mustScan(t, srv, root)
	h := srv.NewRouter()
	ids := []string{}
	for _, p := range []string{"Stays/1.cbz", "Goes/1.cbz", "Part/1.cbz", "Part/2.cbz"} {
		ids = append(ids, pathToID(p))
		get(h, "/comics/"+pathToID(p)+"/cover")
		get(h, "/comics/"+pathToID(p)+"/pages/0/thumbnail")
	}
	mine := filepath.Join(srv.CoverDir, "my picture.jpg")
	os.WriteFile(mine, page, 0o644)
	half := filepath.Join(srv.CoverDir, ".saving-1.tmp")
	os.WriteFile(half, page, 0o644)
	os.Chtimes(half, time.Now().Add(-2*time.Hour), time.Now().Add(-2*time.Hour))
	have := func() (n int) {
		for _, id := range ids {
			for _, p := range []string{filepath.Join(srv.CoverDir, "comic_"+id+".jpg"), srv.pageThumbDir(id)} {
				if _, err := os.Stat(p); err == nil {
					n++
				}
			}
		}
		covers, _ := filepath.Glob(filepath.Join(srv.CoverDir, "series_*.jpg"))
		return n + len(covers)
	}
	if n := have(); n != 8+4 {
		t.Fatalf("%d pictures", n)
	}
	if mustScan(t, srv, root); have() != 12 {
		t.Fatalf("a scan left %d pictures of 12", have())
	}
	away := t.TempDir()
	os.Rename(filepath.Join(root, "Goes"), filepath.Join(away, "Goes"))
	os.Rename(filepath.Join(root, "Part/2.cbz"), filepath.Join(away, "2.cbz"))
	if mustScan(t, srv, root); have() != 12-3-2 {
		t.Errorf("%d pictures, want 7", have())
	}
	if _, err := os.Stat(mine); err != nil {
		t.Error("removed a file that isn't LCS's")
	}
	if _, err := os.Stat(half); err == nil {
		t.Error("half a picture stays")
	}

	// They are back when the comics are.
	os.Rename(filepath.Join(away, "Goes"), filepath.Join(root, "Goes"))
	os.Rename(filepath.Join(away, "2.cbz"), filepath.Join(root, "Part/2.cbz"))
	mustScan(t, srv, root)
	keeper(t, srv).makeSeries()
	wantCover(t, srv, "/library/goes/cover", "green 700x1000")
	wantCover(t, srv, "/comics/"+pathToID("Part/2.cbz")+"/cover", "green 700x1000")
}

func TestPicturesStayWhileADriveIsAway(t *testing.T) {
	srv, root := coverServer(t)
	other := t.TempDir()
	writeZipOf(t, filepath.Join(root, "A/1.cbz"), "1.jpg", picture(t, 70, 100, red))
	writeZipOf(t, filepath.Join(other, "B/1.cbz"), "1.jpg", picture(t, 70, 100, red))
	mustScan(t, srv, root, other)
	store.SetOfflineRoots([]string{other})
	defer store.SetOfflineRoots(nil)
	if _, err := scanWith(t, srv, root, other); err != nil {
		t.Logf("scan: %v", err)
	}
	if _, err := os.Stat(filepath.Join(srv.CoverDir, "series_b.jpg")); err != nil {
		t.Error("the cover of a series whose drive is away is gone")
	}
}

func TestCreditsFromTheNextComic(t *testing.T) {
	srv, root := coverServer(t)
	info := func(p, xml string) {
		writeInfoZip(t, filepath.Join(root, p), "<ComicInfo>"+xml+"</ComicInfo>", "1.jpg")
	}
	info("None/1.cbz", "<Title>One</Title>")
	info("None/2.cbz", "<Writer>Ann</Writer><Year>1999</Year>")
	info("None/3.cbz", "<Writer>Bob</Writer><Penciller>Cy</Penciller><Publisher>Marvel</Publisher>")
	os.MkdirAll(filepath.Join(root, "Bad"), 0o755)
	os.WriteFile(filepath.Join(root, "Bad/1.cbz"), []byte("not a comic"), 0o644)
	info("Bad/2.cbz", "<Writer>Ann</Writer><Penciller>Cy</Penciller><Publisher>Marvel</Publisher>")
	info("Own/1.cbz", "<Writer>Zed</Writer>")
	info("Own/2.cbz", "<Writer>Ann</Writer><Penciller>Cy</Penciller>")
	mustScan(t, srv, root)
	check := func(id, want string) {
		t.Helper()
		sr, err := srv.Store.GetSeries(id)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(sr.Writer, "/", sr.Penciller, "/", sr.Publisher, "/", sr.Year); got != want {
			t.Errorf("%s: %s, want %s", id, got, want)
		}
	}
	check("none", "Ann/Cy/Marvel/0")
	check("bad", "Ann/Cy/Marvel/0")
	check("own", "Zed/Cy//0")

	// The first comic's own win once it has them.
	info("None/1.cbz", "<Writer>First</Writer>")
	mustScan(t, srv, root)
	check("none", "First/Cy/Marvel/0")
}

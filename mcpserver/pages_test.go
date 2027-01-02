package mcpserver

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"

	"github.com/rthaines211/gutter-server/internal/testvine"
	"github.com/rthaines211/gutter-server/server"
)

// drawnPage is a made-up page: each page its own color in the middle, and lettering
// as small as comics have it, 13 pixels of a page 1,988 wide.
func drawnPage(w, h, n int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(w/4, h/4, 3*w/4, 3*h/4), image.NewUniform(pageColor(n)), image.Point{}, draw.Src)
	for _, y := range []int{60, h - 60} {
		d := font.Drawer{Dst: img, Src: image.Black, Face: basicfont.Face7x13, Dot: fixed.P(60, y)}
		d.DrawString(fmt.Sprintf("Page %d: the paper moon rose over Lantern Street, 1929.", n))
	}
	var out bytes.Buffer
	png.Encode(&out, img)
	return out.Bytes()
}

func pageColor(n int) color.RGBA { return color.RGBA{uint8(20 * n), 120, uint8(255 - 20*n), 255} }

// drawnComic has ten pages.
func drawnComic(t *testing.T) []byte {
	t.Helper()
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for n := 1; n <= 10; n++ {
		w, err := z.Create(fmt.Sprintf("%02d.png", n))
		if err != nil {
			t.Fatal(err)
		}
		w.Write(drawnPage(600, 900, n))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// look calls look_at_page and gives its words and its picture, or the refusal.
func look(t *testing.T, cs *mcp.ClientSession, args map[string]any) (text string, pic image.Image, refused bool) {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "look_at_page", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range res.Content {
		switch c := c.(type) {
		case *mcp.TextContent:
			text += c.Text
		case *mcp.ImageContent:
			if pic, err = jpeg.Decode(bytes.NewReader(c.Data)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if res.IsError != (pic == nil) {
		t.Fatalf("%q, a picture: %v", text, pic != nil)
	}
	return text, pic, res.IsError
}

// showsPage says whether the picture is that page.
func showsPage(pic image.Image, n int) bool {
	b := pic.Bounds()
	r, _, bl, _ := pic.At(b.Dx()/2, b.Dy()/2).RGBA()
	want := pageColor(n)
	near := func(a uint32, b uint8) bool { return max(int(a>>8), int(b))-min(int(a>>8), int(b)) < 8 }
	return near(r, want.R) && near(bl, want.B)
}

// The whole way: a page turned on an iPad, what Claude then knows, and which pages it
// may see, against LCS itself.
func TestPagesForReal(t *testing.T) {
	_, web := realServer(t, &testvine.Site{}, map[string]int{"Paper Moons": 3}, drawnComic(t))
	dir := t.TempDir()
	cs := connect(t, NewServer(Config{URL: web.URL, Password: pw, Dir: dir}, NewLibrary(NewClient(web.URL, pw))))
	series := call[findOut](t, cs, "find_series", nil).Series[0].ID
	var all struct {
		Issues []struct{ ID, Name string }
	}
	askReal(t, web, "/library/"+series, &all)
	turn := func(device string, comic, page int) {
		t.Helper()
		r, _ := http.NewRequest("PUT", web.URL+"/reading/"+all.Issues[comic].ID, strings.NewReader(
			fmt.Sprintf(`{"current_page":%d,"total_pages":10}`, page-1)))
		r.SetBasicAuth("lcs", pw)
		if device != "" {
			r.Header.Set("X-Device-ID", device)
			r.Header.Set("X-Device-Name", device)
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil || resp.StatusCode != 200 {
			t.Fatal(err, resp)
		}
		resp.Body.Close()
		// LCS notes a device it sees for the first time just after it answered.
		for end := time.Now().Add(10 * time.Second); device != ""; time.Sleep(5 * time.Millisecond) {
			var now server.NowResponse
			askReal(t, web, "/now", &now)
			if slices.ContainsFunc(now.Devices, func(d server.NowDevice) bool { return d.ID == device }) {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("%s isn't noted", device)
			}
		}
	}
	sw := filepath.Join(dir, "allow-pages")

	// Off at first, and off again at once.
	if text, _, refused := look(t, cs, nil); !refused || text != msgPagesOff {
		t.Fatalf("off: %s", text)
	}
	if err := os.WriteFile(sw, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if text, _, refused := look(t, cs, nil); !refused || text != msgNoneOpen {
		t.Fatalf("nothing open: %s", text)
	}

	turn("iPad", 0, 4)
	now := call[openOut](t, cs, "now_reading", nil)
	if len(now.Comics) != 1 || now.Comics[0].Page != 4 || now.Comics[0].Pages != 10 || !now.Comics[0].Open || now.Comics[0].Device != "iPad" || now.Comics[0].Issue != "Paper Moons 001" {
		t.Fatalf("open %+v", now)
	}
	text, pic, refused := look(t, cs, nil)
	if refused || !showsPage(pic, 4) || !strings.Contains(text, "Paper Moons 001, page 4 of 10.") {
		t.Fatalf("the open page: %s", text)
	}
	turn("iPad", 0, 5)
	if got := call[openOut](t, cs, "now_reading", nil).Comics[0].Page; got != 5 {
		t.Errorf("after a turn it says %d", got)
	}

	// What they have read, and no further.
	first := map[string]any{"series_id": series, "issue": "Paper Moons 001"}
	if _, pic, refused := look(t, cs, with(first, "page", 2)); refused || !showsPage(pic, 2) {
		t.Error("an earlier page is refused")
	}
	for _, args := range []map[string]any{{"page": 6}, with(first, "page", 6), with(first, "page", 10)} {
		if text, _, refused := look(t, cs, args); !refused || !strings.Contains(text, "They are on page 5") || !strings.Contains(text, "spoil") {
			t.Errorf("%v: %s", args, text)
		}
	}
	if _, pic, refused := look(t, cs, with(with(first, "page", 6), "spoilers", true)); refused || !showsPage(pic, 6) {
		t.Error("refused after a yes to spoilers")
	}
	if text, _, refused := look(t, cs, with(first, "page", 11)); !refused || !strings.Contains(text, "10 pages") {
		t.Errorf("no such page: %s", text)
	}
	second := map[string]any{"series_id": series, "issue": "2"}
	if text, pic, refused := look(t, cs, second); refused || !showsPage(pic, 1) {
		t.Errorf("the first page of one not started: %s", text)
	}
	if text, _, refused := look(t, cs, with(second, "page", 2)); !refused || !strings.Contains(text, "haven't started") {
		t.Errorf("one not started: %s", text)
	}
	turn("iPhone", 1, 11) // finished
	if _, pic, refused := look(t, cs, with(second, "page", 9)); refused || !showsPage(pic, 9) {
		t.Error("a finished comic is refused")
	}
	// A place that came from an app which says no device.
	turn("", 2, 3)
	if text, _, refused := look(t, cs, map[string]any{"series_id": series, "issue": "#3", "page": 4}); !refused || !strings.Contains(text, "on page 3") {
		t.Errorf("without a device: %s", text)
	}

	if err := os.Remove(sw); err != nil {
		t.Fatal(err)
	}
	if text, _, refused := look(t, cs, first); !refused || text != msgPagesOff {
		t.Errorf("off again: %s", text)
	}
}

// With the switch off, LCS's server isn't even asked. Turned off midway, the page stays here.
func TestPagesOffAsksNothing(t *testing.T) {
	var s shelf
	s.add("a", "A", 1)
	f := s.serve(t)
	dir := t.TempDir()
	cs := connect(t, NewServer(Config{URL: f.srv.URL, Password: pw, Dir: dir}, f.library()))
	if _, _, refused := look(t, cs, map[string]any{"series_id": "a", "issue": "1"}); !refused {
		t.Fatal("not refused")
	}
	f.mu.Lock()
	asked := slices.Clone(f.reqs)
	f.mu.Unlock()
	if len(asked) != 0 {
		t.Errorf("asked %v", asked)
	}

	sw := filepath.Join(dir, "allow-pages")
	os.WriteFile(sw, nil, 0o600)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/now":
			http.NotFound(w, r)
		case strings.HasPrefix(r.URL.Path, "/comics/"):
			os.Remove(sw)
			w.Write(drawnPage(60, 90, 1))
		case r.URL.Path == "/sync":
			w.Write([]byte(body(1, ser("a", "A", "i1"), `"a"`, prog("i1", 0, 5), `"i1"`)))
		default:
			w.Write([]byte(`{"sessions":[]}`))
		}
	}))
	defer web.Close()
	cs = connect(t, NewServer(Config{URL: web.URL, Password: pw, Dir: dir}, NewLibrary(NewClient(web.URL, pw))))
	if text, _, refused := look(t, cs, nil); !refused || text != msgPagesOff {
		t.Errorf("turned off midway: %s", text)
	}
}

// An older server can't say what's open: it is the place saved last.
func TestNowReadingFromAnOlderServer(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sync":
			at := func(id string, page int, ago time.Duration) string {
				b, _ := json.Marshal(map[string]any{"comic_id": id, "current_page": page, "total_pages": 20, "updated_at": now.Add(-ago).Format(time.RFC3339)})
				return string(b)
			}
			w.Write([]byte(body(1, ser("a", "A", "i1")+","+ser("b", "B", "i2"), `"a","b"`, at("i1", 3, time.Hour)+","+at("i2", 6, time.Minute), `"i1","i2"`)))
		case "/stats/history":
			w.Write([]byte(`{"sessions":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer web.Close()
	got := call[openOut](t, connect(t, NewServer(Config{URL: web.URL, Password: pw}, NewLibrary(NewClient(web.URL, pw)))), "now_reading", nil)
	if len(got.Comics) != 1 || got.Comics[0].SeriesID != "b" || got.Comics[0].Page != 7 || !got.Comics[0].Open {
		t.Errorf("got %+v", got)
	}
}

func TestPagePicture(t *testing.T) {
	noise := func(w, h int) []byte { // the worst there is for a JPEG
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		rand.New(rand.NewSource(1)).Read(img.Pix)
		var out bytes.Buffer
		jpeg.Encode(&out, img, &jpeg.Options{Quality: 95})
		return out.Bytes()
	}
	squares := func(w, h int) int { return ((w + 27) / 28) * ((h + 27) / 28) }
	for _, c := range []struct {
		name        string
		data        []byte
		part, parts int
		w, h        int // 0: only the limits
	}{
		{"a page", drawnPage(1988, 3056, 1), 0, 2, 1530, 2353},
		{"its top half, pixel for pixel", drawnPage(1988, 3056, 1), 1, 2, 1988, 1680},
		{"a small page isn't made larger", drawnPage(600, 900, 1), 0, 2, 600, 900},
		{"two pages in one", drawnPage(3976, 3056, 1), 0, 2, 0, 0},
		{"its right half", drawnPage(3976, 3056, 1), 2, 2, 0, 0},
		{"a strip", drawnPage(800, 12000, 1), 0, 10, 800, 1260},
		{"its end", drawnPage(800, 12000, 1), 10, 10, 800, 1200},
		{"noise", noise(2000, 3000), 0, 2, 0, 0},
	} {
		pic, _, parts, err := pagePicture(c.data, c.part)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(pic))
		if err != nil {
			t.Fatal(err)
		}
		if len(pic) > maxPicture || max(cfg.Width, cfg.Height) > maxSide || squares(cfg.Width, cfg.Height) > 4784 || parts != c.parts {
			t.Errorf("%s: %d bytes, %d by %d, %d parts", c.name, len(pic), cfg.Width, cfg.Height, parts)
		}
		if c.w > 0 && (abs(cfg.Width-c.w) > 2 || abs(cfg.Height-c.h) > 2) {
			t.Errorf("%s: %d by %d", c.name, cfg.Width, cfg.Height)
		}
		t.Logf("%s: %d by %d, %d KB", c.name, cfg.Width, cfg.Height, len(pic)/1000)
		if d := os.Getenv("PAGE_PICTURES"); d != "" {
			os.WriteFile(filepath.Join(d, strings.ReplaceAll(c.name, " ", "-")+".jpg"), pic, 0o600)
		}
	}
	for _, bad := range []struct {
		data []byte
		part int
	}{{[]byte("not a picture"), 0}, {drawnPage(60, 90, 1), 3}, {drawnPage(80, 1200, 1), 11}} {
		if _, _, _, err := pagePicture(bad.data, bad.part); err == nil {
			t.Error("no error")
		}
	}
}

func abs(n int) int { return max(n, -n) }

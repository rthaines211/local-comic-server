package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/cache"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// writtenPage is a page with lines of text on a color, as a scan is: a JPEG.
func writtenPage(t *testing.T, ttf []byte, size float64, paper, ink color.Color, lines ...string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1000, 1500))
	draw.Draw(img, img.Bounds(), image.NewUniform(paper), image.Point{}, draw.Src)
	f, err := opentype.Parse(ttf)
	if err != nil {
		t.Fatal(err)
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72})
	if err != nil {
		t.Fatal(err)
	}
	defer face.Close()
	for i, line := range lines {
		d := font.Drawer{Dst: img, Src: image.NewUniform(ink), Face: face}
		d.Dot = fixed.Point26_6{X: (fixed.I(1000) - d.MeasureString(line)) / 2, Y: fixed.I(400 + i*int(size*1.6))}
		d.DrawString(line)
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// Task 572: with the text reader that is really there, the Mac's own or tesseract, and
// three collected editions that print their chapters each in its own way.
func TestFindChaptersReadsCollectedEditions(t *testing.T) {
	if _, err := osexec.LookPath("tesseract"); err != nil && runtime.GOOS != "darwin" {
		t.Skip("no text reader here")
	}
	story := func() []byte {
		return writtenPage(t, goregular.TTF, 30, color.White, color.Black,
			"I went down to the harbor before the sun was up,", "and the boats were gone, every one of them.",
			"Nobody in the village would tell me where.", "So I sat down on the wall and waited for the rain.")
	}
	paper, night, red := color.RGBA{240, 225, 190, 255}, color.RGBA{20, 20, 40, 255}, color.RGBA{150, 20, 20, 255}
	editions := map[string]func(n int) []byte{
		"Iron Garden": func(n int) []byte {
			return writtenPage(t, gobold.TTF, 80, paper, color.Black, fmt.Sprintf("IRON GARDEN #%d", n))
		},
		"Night Letters": func(n int) []byte {
			return writtenPage(t, gobold.TTF, 90, night, color.White, "CHAPTER", []string{"ONE", "TWO", "THREE"}[n-1])
		},
		"Harbor Lights": func(n int) []byte {
			return writtenPage(t, goregular.TTF, 70, red, paper, "Harbor Lights", fmt.Sprintf("Part %d", n))
		},
	}
	dir := t.TempDir()
	srv := NewServer([]string{dir}, nil, cache.NewLRU(10))
	srv.AuthOff = true
	routes := srv.NewRouter()
	for name, divider := range editions {
		file := name + " Omnibus.cbz"
		var b bytes.Buffer
		zw := zip.NewWriter(&b)
		for p := range 12 {
			page := story()
			if p%4 == 0 {
				page = divider(p/4 + 1)
			}
			w, err := zw.Create(fmt.Sprintf("%03d.jpg", p))
			if err != nil {
				t.Fatal(err)
			}
			w.Write(page)
		}
		zw.Close()
		if err := os.WriteFile(filepath.Join(dir, file), b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}

		ask := func(method, path string, to any) {
			t.Helper()
			w := httptest.NewRecorder()
			routes.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader("{}")))
			if w.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", path, w.Code, w.Body)
			}
			if err := json.Unmarshal(w.Body.Bytes(), to); err != nil {
				t.Fatal(err)
			}
		}
		var first struct{ JobID, Note string }
		ask("POST", "/comics/"+pathToID(file)+"/detect-chapters", &first)
		if first.JobID == "" {
			t.Fatalf("no search began: %+v", first)
		}
		var now struct {
			Done       bool
			Candidates []struct {
				Page  int
				Title string
			}
		}
		began := time.Now()
		for !now.Done && time.Since(began) < time.Minute {
			time.Sleep(50 * time.Millisecond)
			ask("GET", "/comics/"+pathToID(file)+"/detect-chapters/status?job="+first.JobID, &now)
		}
		var at []int
		for _, c := range now.Candidates {
			at = append(at, c.Page)
		}
		if !slices.Equal(at, []int{0, 4, 8}) {
			t.Errorf("%s: chapters = %+v, want pages 0, 4 and 8", name, now.Candidates)
		}
		t.Logf("%s: 12 pages in %v, %+v", name, time.Since(began).Round(time.Millisecond), now.Candidates)
	}
}

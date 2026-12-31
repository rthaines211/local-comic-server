package admin

import (
	"archive/zip"
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/rthaines211/gutter-server/config"
	"github.com/rthaines211/gutter-server/store"
)

type fakeWB struct{ starts, stops int }

func (f *fakeWB) Start() { f.starts++ }
func (f *fakeWB) Stop()  { f.stops++ }

// wbEnv wires a real config file and a counting fake worker into a review env.
func wbEnv(t *testing.T) (*reviewEnv, *fakeWB, string) {
	t.Helper()
	e := newReviewEnv(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	yaml := "port: 9090\ncomic_dirs:\n  - " + e.a.ComicDirs[0] + "\n"
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	e.a.Config = cfg
	f := &fakeWB{}
	e.a.NewWritebackWorker = func() WritebackRunner { return f }
	return e, f, path
}

func TestAPIWritebackToggle(t *testing.T) {
	t.Setenv("GUTTER_WRITEBACK", "") // an inherited value would lock the toggle
	e, f, _ := wbEnv(t)
	if w := e.do("PUT", "/admin/writeback", `{"enabled":true}`); w.Code != 200 {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	m := decodeMap(t, e.do("GET", "/admin/writeback", "").Body.Bytes())
	if m["enabled"] != true || m["writable"] != true || m["env_locked"] != false {
		t.Fatalf("body = %v", m)
	}
	if _, ok := m["counts"].(map[string]any)["pending"]; !ok {
		t.Fatalf("counts = %v", m["counts"])
	}
	e.do("PUT", "/admin/writeback", `{"enabled":true}`)
	if f.starts != 1 {
		t.Fatalf("starts = %d, want 1", f.starts)
	}
	if w := e.do("PUT", "/admin/writeback", `{"enabled":false}`); w.Code != 200 {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	if f.stops != 1 {
		t.Fatalf("stops = %d, want 1", f.stops)
	}
	if m := decodeMap(t, e.do("GET", "/admin/writeback", "").Body.Bytes()); m["enabled"] != false {
		t.Fatalf("body = %v", m)
	}
}

func TestAPIWritebackReadOnly(t *testing.T) {
	t.Setenv("GUTTER_WRITEBACK", "")
	e, f, path := wbEnv(t)
	dir := e.a.ComicDirs[0]
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	if !isReadOnly(dir) {
		t.Skip("directory stays writable (running as root?)")
	}
	before, _ := os.ReadFile(path)
	if w := e.do("PUT", "/admin/writeback", `{"enabled":true}`); w.Code != http.StatusConflict {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	after, _ := os.ReadFile(path)
	if f.starts != 0 || string(before) != string(after) {
		t.Fatalf("starts = %d, config changed = %v", f.starts, string(before) != string(after))
	}
}

func isReadOnly(dir string) bool {
	f, err := os.CreateTemp(dir, "x")
	if err != nil {
		return true
	}
	f.Close()
	os.Remove(f.Name())
	return false
}

func TestAPIWritebackEnvLocked(t *testing.T) {
	t.Setenv("GUTTER_WRITEBACK", "false")
	e, f, path := wbEnv(t)
	before, _ := os.ReadFile(path)
	for _, body := range []string{`{"enabled":true}`, `{"enabled":false}`} {
		if w := e.do("PUT", "/admin/writeback", body); w.Code != http.StatusConflict {
			t.Fatalf("%s: status = %d: %s", body, w.Code, w.Body)
		}
	}
	after, _ := os.ReadFile(path)
	if f.starts != 0 || f.stops != 0 || string(before) != string(after) {
		t.Fatalf("starts=%d stops=%d changed=%v", f.starts, f.stops, string(before) != string(after))
	}
	if m := decodeMap(t, e.do("GET", "/admin/writeback", "").Body.Bytes()); m["env_locked"] != true {
		t.Fatalf("body = %v", m)
	}
}

func TestAPIWritebackEnqueue(t *testing.T) {
	e := newReviewEnv(t)
	sid := "saga"
	if err := e.st.UpsertSeries(store.Series{ID: sid, Name: "Saga", FolderPath: t.TempDir(), IssueCount: 2}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.ReplaceIssues(sid, []store.Issue{
		{ID: "saga-1", SeriesID: sid, Filename: "Saga 001.cbz", Number: "1"},
		{ID: "saga-2", SeriesID: sid, Filename: "Saga 002.cbz", Number: "2"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.UpsertSeriesMatch(store.SeriesMatch{SeriesID: sid, Source: store.SourceComicVine, VolumeID: "49019", State: store.MatchStateConfirmed, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	w := e.do("POST", "/admin/writeback/enqueue", "")
	if w.Code != 200 {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	if m := decodeMap(t, w.Body.Bytes()); m["enqueued"] != float64(2) {
		t.Fatalf("body = %v", m)
	}
}

// Two comics with typed titles wait, and a PDF, which can't hold details.
func waitingEnv(t *testing.T) (*reviewEnv, *fakeWB, string) {
	t.Helper()
	t.Setenv("GUTTER_WRITEBACK", "")
	e, f, _ := wbEnv(t)
	dir := filepath.Join(e.a.ComicDirs[0], "Saga (2012)")
	must(t, os.MkdirAll(dir, 0o755))
	must(t, e.st.UpsertSeries(store.Series{ID: "saga", Name: "Saga", FolderPath: dir}))
	var issues []store.Issue
	for i, name := range []string{"Saga 001.cbz", "Saga 002.cbz", "Saga 003.pdf"} {
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		for n, text := range map[string]string{"1.jpg": "page", "ComicInfo.xml": "<ComicInfo><Title>Old</Title></ComicInfo>"} {
			w, err := z.Create(n)
			must(t, err)
			w.Write([]byte(text))
		}
		must(t, z.Close())
		must(t, os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o644))
		issues = append(issues, store.Issue{ID: fmt.Sprintf("saga-%d", i+1), SeriesID: "saga", Filename: name, Number: fmt.Sprint(i + 1), Position: i})
	}
	must(t, e.st.ReplaceIssues("saga", issues))
	title := "New"
	for _, i := range issues {
		must(t, e.st.UpdateIssueMetadata(i.ID, store.IssueMetadataPatch{Title: &title}))
		must(t, e.st.EnqueueWriteback(i.ID))
	}
	return e, f, dir
}

func waitingNow(t *testing.T, e *reviewEnv) string {
	t.Helper()
	m := decodeMap(t, e.do("GET", "/admin/writeback", "").Body.Bytes())
	w, c := m["waiting"].(map[string]any), m["counts"].(map[string]any)
	return fmt.Sprint(w["comics"], " of ", w["series"], ", left out ", c["left_out"])
}

func TestAPIWritebackSaysWhatWaits(t *testing.T) {
	e, _, _ := waitingEnv(t)
	if got := waitingNow(t, e); got != "2 of 1, left out 0" {
		t.Fatalf("waiting: %s", got)
	}
	items := decodeMap(t, e.do("GET", "/admin/writeback/waiting", "").Body.Bytes())["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["filename"] != "Saga 001.cbz" || items[0].(map[string]any)["series"] != "Saga" {
		t.Errorf("items = %v", items)
	}
	if l := decodeMap(t, e.do("GET", "/admin/writeback/waiting?limit=1", "").Body.Bytes())["items"].([]any); len(l) != 1 {
		t.Errorf("limit: %v", l)
	}
}

func TestAPIWritebackNewEditsOnly(t *testing.T) {
	e, f, _ := waitingEnv(t)
	if w := e.do("PUT", "/admin/writeback", `{"enabled":true,"only_new":true}`); w.Code != 200 || f.starts != 1 {
		t.Fatalf("%d %s, starts %d", w.Code, w.Body, f.starts)
	}
	if job, ok, _ := e.st.NextWritebackJob(); ok {
		t.Fatalf("%s is written all the same", job)
	}
	if got := waitingNow(t, e); got != "0 of 0, left out 3" {
		t.Errorf("after: %s", got)
	}
	// A new edit goes in.
	must(t, e.st.EnqueueWriteback("saga-2"))
	if job, _, _ := e.st.NextWritebackJob(); job != "saga-2" {
		t.Errorf("next = %q", job)
	}
	// Turning it on again while it's on leaves nothing out.
	e.do("PUT", "/admin/writeback", `{"enabled":true,"only_new":true}`)
	if got := waitingNow(t, e); got != "1 of 1, left out 2" {
		t.Errorf("on twice: %s", got)
	}
	e.do("POST", "/admin/writeback/enqueue", "")
	if got := waitingNow(t, e); got != "2 of 1, left out 0" {
		t.Errorf("all of them after all: %s", got)
	}
}

func TestAPIWritebackPreview(t *testing.T) {
	e, _, dir := waitingEnv(t)
	path := filepath.Join(dir, "Saga 001.cbz")
	before, err := os.ReadFile(path)
	must(t, err)
	w := e.do("GET", "/admin/writeback/preview/saga-1", "")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	m := decodeMap(t, w.Body.Bytes())
	first := m["changes"].([]any)[0].(map[string]any)
	if m["filename"] != "Saga 001.cbz" || first["field"] != "Title" || first["old"] != "Old" || first["new"] != "New" {
		t.Errorf("preview = %s", w.Body)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Error("the preview changed the file")
	}
	if w := e.do("GET", "/admin/writeback/preview/saga-3", ""); w.Code != 200 || decodeMap(t, w.Body.Bytes())["kept"] == "" {
		t.Errorf("a PDF: %d %s", w.Code, w.Body)
	}
	if w := e.do("GET", "/admin/writeback/preview/nope", ""); w.Code != 404 {
		t.Errorf("an unknown comic: %d", w.Code)
	}
	must(t, os.Remove(path))
	if w := e.do("GET", "/admin/writeback/preview/saga-1", ""); w.Code != 409 {
		t.Errorf("a comic that is gone: %d %s", w.Code, w.Body)
	}
}

func TestAPIWritebackKeepsOriginals(t *testing.T) {
	e, _, dir := waitingEnv(t)
	if m := decodeMap(t, e.do("GET", "/admin/writeback", "").Body.Bytes()); m["keep_originals"] != false {
		t.Fatalf("at first = %v", m["keep_originals"])
	}
	e.do("PUT", "/admin/writeback", `{"enabled":true,"keep_originals":true}`)
	e.do("PUT", "/admin/writeback", `{"enabled":false}`) // which leaves it
	if m := decodeMap(t, e.do("GET", "/admin/writeback", "").Body.Bytes()); m["keep_originals"] != true {
		t.Fatalf("after = %v", m["keep_originals"])
	}
	at := filepath.Join(e.a.ComicDirs[0], ".lcs-originals")
	must(t, os.MkdirAll(at, 0o755))
	must(t, os.Rename(filepath.Join(dir, "Saga 001.cbz"), filepath.Join(at, "Saga 001.cbz")))
	m := decodeMap(t, e.do("GET", "/admin/writeback/originals", "").Body.Bytes())
	if m["comics"] != float64(1) || m["bytes"].(float64) < 1 || m["folders"].([]any)[0] != at {
		t.Errorf("originals = %v", m)
	}
}

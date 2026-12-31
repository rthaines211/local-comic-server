package wholeserver

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/adler32"
	"hash/crc32"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// testdata/updates holds a library file from every server version people have
// had: made by that version's own program, used over HTTP the way SpinRack uses
// it (useLibrary), and beside each what that version answered afterwards. Each
// file is updated by today's server here, and nothing in it may be lost.
//
// To add the version that is about to ship, or make one again:
//
//	git worktree add --detach /tmp/lcs-old <commit> && (cd /tmp/lcs-old && go build -o /tmp/lcs-server .)
//	OLD_SERVER=/tmp/lcs-server OLD_VERSION=1.3.0 go test ./internal/wholeserver -run MakeOldLibrary -v
//
// A file is of no use when it is made again with a later program: never do that
// to make a failing test pass.
const (
	oldLibraries = "testdata/updates"
	folderA      = "/lcs-comics-a" // stands for the comics folders in the files
	folderB      = "/lcs-comics-b"
)

// oldComics are the comics of those libraries, in two folders. Their names and
// pages must stay as they are: the files know them by path, and matching knows
// them by their first page.
func oldComics(t *testing.T, a, b string) {
	t.Helper()
	n := 0
	comic := func(root, path string, names ...string) {
		var es []entry
		for _, name := range names {
			n++
			data := steadyPicture(n)
			if strings.Contains(name, "__MACOSX") || strings.HasSuffix(name, ".xml") {
				data = []byte("<ComicInfo><Publisher>Shueisha Inc</Publisher><Writer>Eiichiro Oda</Writer><Genre>Adventure</Genre><Year>2003</Year></ComicInfo>")
			}
			es = append(es, entry{name, data})
		}
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, stored(t, es), 0o644); err != nil {
			t.Fatal(err)
		}
		at := time.Date(2026, 3, 1, 12, 0, n, 0, time.UTC)
		os.Chtimes(full, at, at)
	}
	plain := []string{"p1.jpg", "p2.jpg", "p3.jpg", "p4.jpg", "p5.jpg", "p6.jpg"}
	comic(a, "Saga (2012)/Saga 001 (2012).cbz", plain...)
	comic(a, "Saga (2012)/Saga 002 (2012).cbz", plain...)
	comic(a, "Saga (2012)/Saga 003 (2012).cbz", plain...)
	comic(a, "Batman (2016)/Batman 001 (2016).cbz", plain...)
	comic(a, "Batman (2016)/Batman 002 (2016).cbz", plain...)
	comic(a, "Batman Annual (2016)/Batman Annual 001 (2016).cbz", plain...)
	comic(a, "One Piece/One Piece v01.cbz", append(plain, "ComicInfo.xml")...)
	comic(a, "One Piece/One Piece v02.cbz", append(plain, "ComicInfo.xml")...)
	comic(a, "Astérix/Astérix 01 - Le Gaulois.cbz", plain...)
	comic(a, "Astérix/Astérix 02.cbz", plain...)
	// Page numbers changed with natural order, junk files, covers and new kinds
	// of pages: server/page_order.go.
	comic(a, "Odd Pages/Odd Pages 001.cbz", "1.jpg", "2.jpg", "3.jpg", "10.jpg", "11.jpg", "20.jpg")
	comic(a, "Odd Pages/Odd Pages 002.cbz", "__MACOSX/._01.jpg", "__MACOSX/._02.jpg", "01.jpg", "02.jpg", "03.jpg", "04.jpg")
	comic(a, "Odd Pages/Odd Pages 003.cbz", "01.jpg", "02.jpg", "03.jpg", "cover.jpg")
	// Names whose numbers later versions read otherwise.
	comic(a, "Odd Names/Odd Names ½.cbz", plain...)
	comic(a, "Odd Names/Odd Names 1.MU.cbz", plain...)
	comic(a, "Odd Names/2000 AD 1234.cbz", plain...)
	comic(b, "Hellboy (1994)/Hellboy 001.cbz", plain...)
	comic(b, "Hellboy (1994)/Hellboy 002.cbz", plain...)
	// Folders in folders, which later versions make one series of.
	comic(b, "Naruto/Naruto v01/Naruto v01 c001.cbz", plain...)
	comic(b, "Naruto/Naruto v02/Naruto v02 c008.cbz", plain...)
	comic(b, "Naruto/Naruto c700.cbz", plain...)
	comic(b, "Marvel/Thor (1998)/Thor 001.cbz", plain...)
	comic(b, "Marvel/Thor (1998)/Thor 002.cbz", plain...)
	comic(b, "Loose One 001.cbz", plain...)
}

// steadyPicture is a page that is the same whatever version of Go runs this: a
// gray PNG written out by hand, with nothing in it compressed. The older libraries
// know the sizes of their files, and which picture each page is.
func steadyPicture(n int) []byte {
	const wide, high = 60, 90
	var rows []byte
	for y := range high {
		rows = append(rows, 0) // no filter
		for x := range wide {
			rows = append(rows, byte(n*37+x*(n%5+1)+y*(n%7+1)+n/7))
		}
	}
	b := []byte("\x89PNG\r\n\x1a\n")
	chunk := func(kind string, data []byte) {
		b = binary.BigEndian.AppendUint32(b, uint32(len(data)))
		from := len(b)
		b = append(append(b, kind...), data...)
		b = binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(b[from:]))
	}
	chunk("IHDR", []byte{0, 0, 0, wide, 0, 0, 0, high, 8, 0, 0, 0, 0})
	n16 := uint16(len(rows))
	z := []byte{0x78, 0x01, 1, byte(n16), byte(n16 >> 8), byte(^n16), byte(^n16 >> 8)}
	chunk("IDAT", binary.BigEndian.AppendUint32(append(z, rows...), adler32.Checksum(rows)))
	chunk("IEND", nil)
	return b
}

func stored(t *testing.T, es []entry) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, e := range es {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: e.name, Method: zip.Store})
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

// matchingData is a tiny one of the file LCS matches with.
func matchingData(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	run := func(q string, args ...any) {
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	run(`CREATE TABLE cv_publisher (id INTEGER PRIMARY KEY, name TEXT, image_url TEXT, site_detail_url TEXT);
	CREATE TABLE cv_volume (id INTEGER PRIMARY KEY, name TEXT NOT NULL, aliases TEXT, start_year TEXT,
		publisher_id INTEGER, count_of_issues INTEGER, description TEXT, image_url TEXT, site_detail_url TEXT);
	CREATE TABLE cv_issue (id INTEGER PRIMARY KEY, volume_id INTEGER NOT NULL, name TEXT,
		issue_number TEXT, cover_date TEXT, store_date TEXT, description TEXT,
		image_url TEXT, site_detail_url TEXT, character_credits TEXT, person_credits TEXT, team_credits TEXT,
		location_credits TEXT, story_arc_credits TEXT, associated_images TEXT);
	CREATE TABLE comic_covers (id INTEGER PRIMARY KEY, cvid INTEGER, ct_phash TEXT, ct_ahash TEXT, cv_url TEXT);
	CREATE TABLE comic_files (id INTEGER PRIMARY KEY, filename TEXT, file_size INTEGER, md5_hash TEXT,
		first_page_md5 TEXT, tth_hash TEXT, ct_phash TEXT, ct_ahash TEXT, cvid INTEGER);
	CREATE INDEX idx_issue_number ON cv_issue(volume_id, issue_number);
	INSERT INTO cv_publisher(id, name) VALUES (10, 'Image'), (11, 'DC Comics'), (12, 'Dark Horse Comics');`)
	for _, v := range []struct {
		id, publisher, issues int
		name, year            string
	}{{49019, 10, 6, "Saga", "2012"}, {91273, 11, 4, "Batman", "2016"}, {3000, 12, 4, "Hellboy", "1994"}, {3001, 12, 3, "Hellboy Junior", "1994"}} {
		run(`INSERT INTO cv_volume(id, name, aliases, start_year, publisher_id, count_of_issues, description) VALUES (?,?,'',?,?,?,?)`,
			v.id, v.name, v.year, v.publisher, v.issues, "About "+v.name)
		for i := 1; i <= v.issues; i++ {
			run(`INSERT INTO cv_issue(id, volume_id, name, issue_number, cover_date, description, person_credits, character_credits)
				VALUES (?,?,?,?,?,?,'[]','[]')`, v.id*100+i, v.id, fmt.Sprintf("%s Chapter %d", v.name, i), fmt.Sprint(i),
				fmt.Sprintf("%s-%02d-01", v.year, i), "It goes on.")
		}
	}
}

// send makes a request as SpinRack on one iPad, and says what came.
func (s *server) send(t *testing.T, method, path string, body any) (int, []byte) {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(method, s.url+path, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Device-ID", "ipad-1")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, answer
}

// must is send for what every version has to take.
func (s *server) must(t *testing.T, method, path string, body any) []byte {
	t.Helper()
	status, answer := s.send(t, method, path, body)
	if status >= 300 {
		t.Fatalf("%s %s: %d %s", method, path, status, answer)
	}
	return answer
}

type m = map[string]any

// useLibrary reads and arranges the comics the way someone would for a while.
func useLibrary(t *testing.T, s *server) {
	t.Helper()
	all := s.library(t)
	comic := func(part string) string {
		for _, is := range all {
			if strings.Contains(is.Name, part) {
				return is.ID
			}
		}
		return "" // this version doesn't list it
	}
	series := func(part string) string {
		var list []struct{ ID, Name string }
		s.get(t, "/library", &list)
		for _, sr := range list {
			if strings.Contains(sr.Name, part) {
				return sr.ID
			}
		}
		return ""
	}
	at := time.Date(2026, 6, 1, 20, 0, 0, 0, time.UTC)
	read := func(part string, page int, more m) {
		id := comic(part)
		if id == "" {
			t.Logf("this version has no %s", part)
			return
		}
		pages := 0
		for {
			if status, _, _ := s.ask(t, fmt.Sprintf("/comics/%s/pages/%d", id, pages)); status != 200 {
				break
			}
			pages++
		}
		if page < 0 {
			page = pages // finished
		}
		at = at.Add(26 * time.Hour)
		body := m{"current_page": page, "total_pages": pages, "read_at": at.UnixMilli()}
		for k, v := range more {
			body[k] = v
		}
		s.must(t, "PUT", "/reading/"+id, body)
		s.must(t, "POST", "/reading/sessions", m{"comic_id": id, "series_id": seriesOf(all, id),
			"started_at": at.Format(time.RFC3339), "pages_read": page, "duration_s": 60 + 10*page})
	}
	read("Saga 001", -1, nil)
	read("Saga 002", 3, m{"bookmarks": []m{{"page_num": 2, "note": "The cat"}, {"page_num": 4, "note": ""}}})
	read("Batman 001", 1, m{"chapters": []m{{"page_num": 0, "title": "Start"}, {"page_num": 3, "title": "Then"}}})
	read("Batman Annual 001", -1, nil)
	read("One Piece v01", 4, nil)
	read("rix 01", 2, nil) // é is stored in two ways
	read("Odd Pages 001", 4, m{"bookmarks": []m{{"page_num": 1, "note": "one"}, {"page_num": 3, "note": "three"}}})
	read("Odd Pages 002", 3, m{"bookmarks": []m{{"page_num": 2, "note": "two"}}})
	read("Odd Pages 003", 2, m{"bookmarks": []m{{"page_num": 3, "note": "last"}}})
	read("Odd Names 1.MU", 5, nil)
	read("Hellboy 001", 2, nil)
	read("Naruto v01 c001", -1, nil)
	read("Naruto v02 c008", 2, nil)
	read("Thor 001", 3, nil)
	read("Loose One 001", 3, nil)
	// Mark one as read and take another back.
	s.must(t, "PUT", "/reading/batch", m{"items": []m{
		{"comic_id": comic("Hellboy 002"), "current_page": 6, "total_pages": 6},
		{"comic_id": comic("Saga 003"), "current_page": 6, "total_pages": 6}}})
	s.must(t, "DELETE", "/reading/batch", m{"comic_ids": []string{comic("Saga 003")}})

	// Names the older ones give a series, and what no version lists.
	var ids []string
	for _, name := range []string{"Saga", "One Piece", "rix", "Hellboy", "Naruto", "Thor", "Batman Annual"} {
		if id := series(name); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for i, name := range []string{"Favourites", "For the kids"} {
		var made struct{ ID int }
		json.Unmarshal(s.must(t, "POST", "/collections", m{"name": name, "icon": "star", "color": "#112233"}), &made)
		for _, id := range ids[i:] {
			s.must(t, "POST", fmt.Sprintf("/collections/%d/series", made.ID), m{"series_id": id})
		}
		if i == 0 {
			back := slices.Clone(ids)
			slices.Reverse(back)
			s.must(t, "PUT", fmt.Sprintf("/collections/%d/series", made.ID), m{"series_ids": back})
		}
	}
	s.must(t, "PUT", "/queues/queue-1", m{"name": "Next up", "icon": "bolt", "color": "#445566", "position": 0, "series_ids": []string{ids[2], ids[0], ids[1]}})
	s.must(t, "PUT", "/queues/queue-2", m{"name": "Someday", "icon": "bookmark", "color": "#445566", "position": 1, "series_ids": []string{ids[3]}})
	if status, _ := s.send(t, "PUT", "/arcs/arc-1", m{"name": "My own order", "issue_ids": []string{comic("Saga 003"), comic("Batman 001"), comic("Saga 001")}}); status != 200 {
		t.Log("this version has no arcs of one's own")
	}
	for _, f := range []struct {
		name string
		when []m
	}{
		{"Half read", []m{{"field": "status", "op": "eq", "value": "in_progress"}}},
		{"By Oda", []m{{"field": "writer", "op": "contains", "value": "oda"}}},
		{"Image, 2012 on", []m{{"field": "publisher", "op": "eq", "value": "Image"}, {"field": "year", "op": "gte", "value": "2012"}}},
	} {
		s.must(t, "POST", "/smart-filters", m{"name": f.name, "icon": "filter_list", "color": "#64B5F6", "conditions": f.when})
	}
	s.must(t, "POST", "/presets", m{"name": "Night", "reading_mode": "scroll", "reading_direction": "rtl", "theme": "black",
		"page_fit": "fitWidth", "page_animation": "fade", "tap_zones": true, "volume_keys": false, "zoom_lock": true})
	var settings m
	json.Unmarshal(s.must(t, "GET", "/settings", nil), &settings)
	settings["reading_direction"], settings["page_fit"], settings["page_animation"] = "rtl", "fitHeight", "none"
	s.must(t, "PUT", "/settings", settings)
	s.must(t, "PUT", "/rename-templates", m{"templates": m{"single": "{series} {number:03}"}})
	s.must(t, "PUT", "/comics/"+comic("Odd Pages 001")+"/pages/2/flag", m{"reason": "panel_missing", "zoom": "panels"})
	if status, answer := s.send(t, "PUT", "/kosync/syncs/progress", m{"document": "0123456789abcdef0123456789abcdef", "progress": "3",
		"percentage": 0.5, "device": "Kobo", "device_id": "K1"}); status != 200 {
		t.Logf("this version has no KOReader sync: %d %s", status, answer)
	}

	// Details typed by hand, and series matched by hand and by itself.
	s.must(t, "PATCH", "/series/"+series("One Piece")+"/metadata", m{"publisher": "Viz Media", "description": "My own words", "year": 1997, "genres": []string{"Pirates", "Adventure"}})
	s.must(t, "PATCH", "/comics/"+comic("One Piece v02")+"/metadata", m{"title": "Typed title", "summary": "Typed summary", "number": "2", "writer": "Me"})
	http.PostForm(s.url+"/_admin/match/run", url.Values{})
	time.Sleep(2 * time.Second)
	s.must(t, "POST", "/review/"+series("Saga")+"/volume", m{"source": "comicvine", "volume_id": "49019"})
	s.must(t, "POST", "/review/"+series("Batman (2016)")+"/volume", m{"source": "comicvine", "volume_id": "91273"})
	s.must(t, "POST", "/review/"+series("Odd Names")+"/dont-match", nil)
	time.Sleep(time.Second)
}

func seriesOf(all []issue, id string) string {
	for _, is := range all {
		if is.ID == id {
			return is.SeriesID
		}
	}
	return ""
}

// questions are what is asked; their answers are compared with those of the version before.
var questions = []string{"/sync", "/collections", "/queues", "/smart-filters", "/presets", "/rename-templates",
	"/settings", "/page-flags", "/stats/history?limit=100", "/reading"}

// before is what a version said about its library when the file was made.
type before struct {
	Answers map[string]any
	// Pages is what picture was on each page the library knows a number of,
	// by "<comic id> place|bookmark|chapter|flag <note or title>".
	Pages map[string]string
}

func (s *server) answers(t *testing.T) map[string]any {
	t.Helper()
	got := map[string]any{}
	for _, path := range questions {
		var v any
		if err := json.Unmarshal(s.must(t, "GET", path, nil), &v); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		got[path] = v
	}
	return got
}

// knownPages looks up the picture of every page number in the library.
func (s *server) knownPages(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	rows, err := db.Query(`
		SELECT comic_id, 'place', current_page FROM reading_progress WHERE current_page < total_pages
		UNION ALL SELECT comic_id, 'bookmark ' || COALESCE(note, ''), page_num FROM bookmarks
		UNION ALL SELECT comic_id, 'chapter ' || title, page_num FROM chapters
		UNION ALL SELECT comic_id, 'flag', page FROM page_flags`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]string{}
	finished, err := db.Query(`SELECT comic_id FROM reading_progress WHERE current_page >= total_pages`)
	if err != nil {
		t.Fatal(err)
	}
	defer finished.Close()
	for finished.Next() {
		var id string
		finished.Scan(&id)
		got[id+" place"] = "finished"
	}
	for rows.Next() {
		var id, what string
		var page int
		if err := rows.Scan(&id, &what, &page); err != nil {
			t.Fatal(err)
		}
		status, _, body := s.ask(t, fmt.Sprintf("/comics/%s/pages/%d", id, page))
		sum := sha256.Sum256(body)
		got[id+" "+what] = hex.EncodeToString(sum[:8])
		if status != 200 {
			got[id+" "+what] = fmt.Sprintf("page %d: %d", page, status)
		}
	}
	return got
}

func openRead(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// TestMakeOldLibrary makes a file of testdata/updates: see there.
func TestMakeOldLibrary(t *testing.T) {
	version := os.Getenv("OLD_VERSION")
	if os.Getenv("OLD_SERVER") == "" || version == "" {
		t.Skip("set OLD_SERVER and OLD_VERSION to make a library with an older server")
	}
	dir := t.TempDir()
	a, b, data := filepath.Join(dir, "a"), filepath.Join(dir, "b"), filepath.Join(dir, "data")
	os.MkdirAll(data, 0o755)
	oldComics(t, a, b)
	cv := filepath.Join(data, "localcv.db")
	matchingData(t, cv)
	s := run(t, os.Getenv("OLD_SERVER"), data, m{"localcv_db_path": cv}, a, b)
	s.scan(t, time.Minute)
	useLibrary(t, s)
	was := before{Answers: s.answers(t), Pages: s.knownPages(t, openRead(t, filepath.Join(data, "gutter.db")))}
	s.stop(t)

	db := openRead(t, filepath.Join(data, "gutter.db"))
	movePaths(t, db, a, folderA, b, folderB)
	clean := filepath.Join(dir, "clean.db")
	if _, err := db.Exec(`VACUUM INTO ?`, clean); err != nil {
		t.Fatal(err)
	}
	left, err := os.ReadFile(clean)
	if err != nil {
		t.Fatal(err)
	}
	if i := bytes.Index(left, []byte(dir)); i >= 0 {
		t.Fatalf("the file still has this computer's path in it: %q", left[max(0, i-100):i+200])
	}
	os.MkdirAll(oldLibraries, 0o755)
	var packed bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&packed, gzip.BestCompression)
	zw.Write(left)
	zw.Close()
	said, _ := json.MarshalIndent(was, "", " ")
	said = []byte(strings.NewReplacer(a, folderA, b, folderB).Replace(string(said)))
	if err := os.WriteFile(filepath.Join(oldLibraries, version+".db.gz"), packed.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldLibraries, version+".json"), said, 0o644); err != nil {
		t.Fatal(err)
	}
}

// movePaths puts other folders in the place of these in all of the library, by
// pairs of from and to.
func movePaths(t *testing.T, db *sql.DB, pairs ...string) {
	t.Helper()
	for _, tb := range tables(t, db) {
		for _, col := range tb.columns {
			for i := 0; i < len(pairs); i += 2 {
				if _, err := db.Exec(fmt.Sprintf(`UPDATE %s SET %[2]s = replace(%[2]s, ?1, ?2) WHERE typeof(%[2]s) = 'text' AND instr(%[2]s, ?1)`,
					tb.name, col), pairs[i], pairs[i+1]); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

type table struct {
	name    string
	columns []string
	key     []string
}

func tables(t *testing.T, db *sql.DB) (all []table) {
	t.Helper()
	rows, err := db.Query(`SELECT m.name, c.name, c.pk FROM sqlite_master m, pragma_table_info(m.name) c
		WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%' ORDER BY m.name, c.cid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, col string
		var pk int
		if err := rows.Scan(&name, &col, &pk); err != nil {
			t.Fatal(err)
		}
		if len(all) == 0 || all[len(all)-1].name != name {
			all = append(all, table{name: name})
		}
		tb := &all[len(all)-1]
		tb.columns = append(tb.columns, col)
		if pk > 0 {
			tb.key = append(tb.key, col)
		}
	}
	return all
}

// rowsOf are the rows of a table by what is in their key columns.
func rowsOf(t *testing.T, db *sql.DB, tb table) map[string]map[string]string {
	t.Helper()
	rows, err := db.Query("SELECT " + strings.Join(tb.columns, ", ") + " FROM " + tb.name)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	keys := tb.key
	if len(sameThing[tb.name]) > 0 {
		keys = sameThing[tb.name]
	}
	all := map[string]map[string]string{}
	for rows.Next() {
		vals := make([]any, len(tb.columns))
		to := make([]any, len(vals))
		for i := range vals {
			to[i] = &vals[i]
		}
		if err := rows.Scan(to...); err != nil {
			t.Fatal(err)
		}
		row, key := map[string]string{}, ""
		for i, col := range tb.columns {
			row[col] = fmt.Sprint(vals[i])
			if b, ok := vals[i].([]byte); ok {
				row[col] = string(b)
			}
			if slices.Contains(keys, col) || len(keys) == 0 {
				key += row[col] + "|"
			}
		}
		all[key] = row
	}
	return all
}

// mayChange are the columns an update or a scan may write again: they come from
// the comics, or say when something was done. Page numbers may change too, and
// knownPages checks that they are still about the same picture. Everything else
// an older version wrote must still be there, as it was.
var mayChange = map[string][]string{
	"bookmarks":        {"page_num", "changed_at", "sent_by"},
	"chapters":         {"page_num"},
	"devices_seen":     {"last_seen", "ip"},
	"file_looks":       {"*"},
	"issue_file_dates": {"*"},
	"issue_enrichment": {"enriched_at"},
	"issues":           {"number", "position", "format"},
	"last_build":       {"build"},
	"library_folders":  {"*"},
	"page_flags":       {"page"},
	"pipeline_pending": {"added_at"},
	"reading_progress": {"current_page", "total_pages", "updated_at"},
	"series":           {"updated_at", "created_at", "cover_path", "issue_count", "year", "folder_stamp", "above_publisher"},
	// The publisher to its usual spelling; the description of a series was that of
	// its first issue in older versions.
	"series_enrichment": {"publisher", "description", "enriched_at"},
	"series_match":      {"updated_at"},
	"story_arcs":        {"updated_at"},
}

// sameThing says which columns tell two rows are about the same thing, where
// that isn't the key.
var sameThing = map[string][]string{
	"page_flags": {"comic_id", "reason", "zoom"},
}

// joined are the series of older versions that are part of another one now.
var joined = strings.NewReplacer("naruto--naruto-v01", "naruto", "naruto--naruto-v02", "naruto")

// gone are the rows that went with those series: what they said is in the rows
// of the series that took them in.
func gone(table, key string) bool {
	return joined.Replace(key) != key && slices.Contains([]string{"series", "series_match", "enrichment_state", "pipeline_pending"}, table)
}

func TestUpdatesLoseNothing(t *testing.T) {
	files, _ := filepath.Glob(oldLibraries + "/*.db.gz")
	if len(files) < 5 {
		t.Fatalf("only %d older libraries", len(files))
	}
	for _, file := range files {
		version := strings.TrimSuffix(filepath.Base(file), ".db.gz")
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			testUpdate(t, version)
		})
	}
}

// unpack puts the library of an older version and its comics in dir: a and b
// are the comics folders, and data holds gutter.db and localcv.db.
func unpack(t *testing.T, version, dir string) (a, b, data string, was before) {
	t.Helper()
	a, b, data = filepath.Join(dir, "a"), filepath.Join(dir, "b"), filepath.Join(dir, "data")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	oldComics(t, a, b)
	matchingData(t, filepath.Join(data, "localcv.db"))
	packed, err := os.Open(filepath.Join(oldLibraries, version+".db.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer packed.Close()
	zr, err := gzip.NewReader(packed)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	library := filepath.Join(data, "gutter.db")
	if err := os.WriteFile(library, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	db := openRead(t, library)
	movePaths(t, db, folderA, a, folderB, b)
	db.Close()
	said, err := os.ReadFile(filepath.Join(oldLibraries, version+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(strings.NewReplacer(folderA, a, folderB, b).Replace(string(said))), &was); err != nil {
		t.Fatal(err)
	}
	return a, b, data, was
}

// TestUnpackOldLibrary leaves one in the folder UNPACK_TO, to try by hand.
func TestUnpackOldLibrary(t *testing.T) {
	to, version := os.Getenv("UNPACK_TO"), os.Getenv("OLD_VERSION")
	if to == "" || version == "" {
		t.Skip("set UNPACK_TO and OLD_VERSION to get a library to try by hand")
	}
	unpack(t, version, to)
}

func testUpdate(t *testing.T, version string) {
	a, b, data, was := unpack(t, version, t.TempDir())
	library, cv := filepath.Join(data, "gutter.db"), filepath.Join(data, "localcv.db")
	db := openRead(t, library)
	old := map[string]map[string]map[string]string{}
	oldTables := tables(t, db)
	for _, tb := range oldTables {
		old[tb.name] = rowsOf(t, db, tb)
	}
	db.Close()

	// NEW_SERVER is for trying an update to another version than this one, or to
	// one after the other: programs, with commas between them.
	programs := strings.Split(os.Getenv("NEW_SERVER"), ",")
	if programs[0] == "" {
		program, err := build()
		if err != nil {
			t.Fatal(err)
		}
		programs[0] = program
	}
	check := func(when string, s *server) {
		db := openRead(t, library)
		for _, tb := range oldTables {
			now := rowsOf(t, db, tb)
			for key, row := range old[tb.name] {
				if gone(tb.name, key) {
					continue
				}
				left, ok := now[joined.Replace(key)]
				if !ok {
					t.Errorf("%s: %s lost %q: %v", when, tb.name, key, row)
					continue
				}
				for _, col := range tb.columns {
					may := mayChange[tb.name]
					if slices.Contains(may, "*") {
						break
					}
					emptied := left[col] == "" || left[col] == "0" && (col == "year" || col == "issue_count")
					if joined.Replace(left[col]) != joined.Replace(row[col]) && (emptied || !slices.Contains(may, col)) {
						t.Errorf("%s: %s %q: %s was %q, is %q", when, tb.name, key, col, row[col], left[col])
					}
				}
			}
		}
		pages := s.knownPages(t, db)
		for what, picture := range was.Pages {
			if pages[what] != picture {
				t.Errorf("%s: %s is on picture %q, was on %q", when, what, pages[what], picture)
			}
		}
		now := s.answers(t)
		for path, answer := range was.Answers {
			same(t, when+": "+path, flat(answer), flat(now[path]))
		}
	}
	for _, program := range programs {
		s := run(t, program, data, m{"localcv_db_path": cv}, a, b)
		time.Sleep(time.Second)
		check("right after", s)
		s.scan(t, time.Minute)
		check("after a scan", s)
		s.stop(t)
		s = run(t, program, data, m{"localcv_db_path": cv}, a, b)
		s.scan(t, time.Minute)
		check("the next day", s)
		s.stop(t)
	}
}

// flat is an answer with what is compared: the issues by themselves, because a
// series can become part of another, and without what mayChange.
func flat(answer any) any {
	o, ok := answer.(map[string]any)
	if !ok || o["series"] == nil {
		return answer
	}
	o = maps.Clone(o)
	var issues, series []any
	for _, sr := range o["series"].([]any) {
		sr := maps.Clone(sr.(map[string]any))
		issues = append(issues, sr["issues"].([]any)...)
		delete(sr, "issues")
		if id := sr["id"].(string); joined.Replace(id) == id && id != "batman-annual-2016" { // whose issue is in batman-2016
			series = append(series, sr)
		}
	}
	o["series"], o["issues"] = series, issues
	return o
}

// notSame are the fields of answers that an update or a scan may change.
var notSame = []string{"updated_at", "created_at", "server_time", "cover_url", "folder_path", "issue_count", "year", "number", "format",
	"current_page", "total_pages", "page_num", "page", "series_name"}

// same tells what is in was and not, or otherwise, in now. New things are fine.
func same(t *testing.T, where string, was, now any) {
	t.Helper()
	switch was := was.(type) {
	case map[string]any:
		now, _ := now.(map[string]any)
		for k, v := range was {
			if ids, ok := v.([]any); ok && k == "series_ids" {
				sameIDs(t, where+" "+k, ids, now[k])
			} else if !slices.Contains(notSame, k) {
				same(t, where+" "+k, v, now[k])
			}
		}
	case []any:
		now, _ := now.([]any)
		for i, v := range was {
			o, ok := v.(map[string]any)
			if !ok {
				if i >= len(now) || !reflect.DeepEqual(v, now[i]) {
					t.Errorf("%s: was %v, is %v", where, was, now)
					return
				}
				continue
			}
			found := false
			for _, n := range now {
				n, _ := n.(map[string]any)
				if !found && n["id"] == o["id"] && n["comic_id"] == o["comic_id"] && n["started_at"] == o["started_at"] && n["title"] == o["title"] {
					same(t, fmt.Sprintf("%s[%v%v]", where, o["id"], o["comic_id"]), v, n)
					found = true
				}
			}
			if !found {
				t.Errorf("%s: lost %v", where, v)
			}
		}
	default:
		if was == "" { // there is something to say now
			return
		}
		if was, ok := was.(string); ok {
			now, _ := now.(string)
			ownWords := was == "It goes on." && strings.HasPrefix(now, "About ") // see mayChange
			if joined.Replace(was) == joined.Replace(now) || ownWords {
				return
			}
		}
		if !reflect.DeepEqual(was, now) {
			t.Errorf("%s: was %v, is %v", where, was, now)
		}
	}
}

// sameIDs checks a list of series: the same ones in the same order.
func sameIDs(t *testing.T, where string, was []any, now any) {
	t.Helper()
	inside := strings.NewReplacer("batman-annual-2016", "batman-2016")
	ids := func(list any) (all []string) {
		l, _ := list.([]any)
		for _, id := range l {
			if id := inside.Replace(joined.Replace(id.(string))); !slices.Contains(all, id) {
				all = append(all, id)
			}
		}
		return all
	}
	if a, b := ids(was), ids(now); !slices.Equal(a, b) && !strings.HasSuffix(where, "/sync series_ids") {
		t.Errorf("%s: was %v, is %v", where, a, b)
	}
}

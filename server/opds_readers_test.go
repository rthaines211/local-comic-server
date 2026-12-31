package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// What a reader app makes of a feed.
type readerFeed struct {
	URL, Title, Next, Previous, Search string
	Entries                            []readerEntry
}

type readerEntry struct {
	Title, Browse, Download, Stream, Cover, Thumb string
	Count, Last                                   int
}

// TestOPDSInOtherReaders walks the whole catalog, checks every feed against the
// official rules of OPDS 1.2, and opens it with the code of three open-source
// readers, which must each find what is there. It needs what
// testdata/opds/fetch.sh gets.
func TestOPDSInOtherReaders(t *testing.T) {
	readers := os.Getenv("OPDS_READERS")
	if readers == "" {
		t.Skip("OPDS_READERS isn't set: see testdata/opds/fetch.sh")
	}
	fx := newShelvesFixture(t)
	addAwkwardSeries(t, fx.srv.Store)
	command := func(program, script string, args ...string) func(dir string) *osexec.Cmd {
		return func(dir string) *osexec.Cmd {
			return osexec.Command(program, append(append([]string{filepath.Join(readers, script)}, args...), dir)...)
		}
	}
	// KOReader is told a little more than the others: see fromKOReader.
	for agent, apps := range map[string]map[string]func(dir string) *osexec.Cmd{
		"KOReader/2026.03": {"KOReader": command("luajit", "koreader.lua", readers)},
		"another app":      {"Foliate": command("node", "foliate.mjs"), "Thorium": command("node", "thorium.mjs")},
	} {
		t.Run(agent, func(t *testing.T) {
			dir := t.TempDir()
			var feeds []string
			want := crawlCatalog(t, fx, agent, dir, &feeds)
			t.Logf("%d feeds", len(want))
			if len(want) < 30 {
				t.Error("that isn't the whole catalog")
			}

			// The rules are for addresses, which can't have { and } in them. Both the
			// rules of OPDS-PSE and of OpenSearch say to use those.
			rules := t.TempDir()
			var files []string
			for _, f := range feeds {
				text, _ := os.ReadFile(filepath.Join(dir, f))
				files = append(files, filepath.Join(rules, f))
				os.WriteFile(filepath.Join(rules, f), []byte(strings.NewReplacer("{", "%7B", "}", "%7D").Replace(string(text))), 0o644)
			}
			// "-i": the rules let an entry have anything in it, IDs of its own too.
			if out, err := osexec.Command("jing", append([]string{"-i", "-c", filepath.Join(readers, "opds.rnc")}, files...)...).CombinedOutput(); err != nil {
				t.Errorf("against the rules: %v\n%s", err, out)
			}

			for name, app := range apps {
				t.Run(name, func(t *testing.T) {
					cmd := app(dir)
					var stderr bytes.Buffer
					cmd.Stderr = &stderr
					out, err := cmd.Output()
					if err != nil {
						t.Fatalf("%v\n%s", err, stderr.String())
					}
					var got []readerFeed
					lines := bufio.NewScanner(bytes.NewReader(out))
					lines.Buffer(nil, 10<<20)
					for lines.Scan() {
						var f readerFeed
						if err := json.Unmarshal(lines.Bytes(), &f); err != nil {
							t.Fatalf("%v: %s", err, lines.Text())
						}
						got = append(got, f)
					}
					if len(got) != len(want) {
						t.Fatalf("it opened %d of %d feeds", len(got), len(want))
					}
					for i, w := range want {
						compareFeeds(t, name, got[i], w)
					}
				})
			}
		})
	}
}

func compareFeeds(t *testing.T, reader string, got, want readerFeed) {
	t.Helper()
	diff := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s is %q, want %q", what, got, want)
		}
	}
	at := func(what string) string { return want.URL + " " + what }
	if reader == "Thorium" {
		want.Search = "" // it asks for the search address by itself
	}
	diff(at("title"), got.Title, want.Title)
	diff(at("next"), got.Next, want.Next)
	diff(at("previous"), got.Previous, want.Previous)
	diff(at("search"), got.Search, want.Search)
	if len(got.Entries) != len(want.Entries) {
		t.Errorf("%s: %d entries, want %d", want.URL, len(got.Entries), len(want.Entries))
		return
	}
	for i, w := range want.Entries {
		if reader != "KOReader" {
			w.Count, w.Last = 0, 0
			if w.Browse != "" {
				w.Cover, w.Thumb = "", "" // they show lists without pictures
			}
		}
		if g := got.Entries[i]; g != w {
			t.Errorf("%s: entry %d is\n%+v, want\n%+v", want.URL, i+1, g, w)
		}
	}
}

// crawlCatalog writes every feed to dir, with index.tsv saying which is which,
// and returns what is in them, read with Go's strict XML reader.
func crawlCatalog(t *testing.T, fx *opdsFixture, agent, dir string, feeds *[]string) []readerFeed {
	t.Helper()
	const host = "http://lcs.example:8081"
	todo := []string{"/opds/", "/opds/search?q=batman+12", "/opds/search?q=saga", "/opds/search?q=%3C%26%22%27", "/opds/search?q=nothing+like+it"}
	seen := map[string]bool{}
	var out []readerFeed
	index, err := os.Create(filepath.Join(dir, "index.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	for len(todo) > 0 {
		path := todo[0]
		todo = todo[1:]
		if seen[path] {
			continue
		}
		seen[path] = true
		req := httptest.NewRequest("GET", path, nil)
		req.SetBasicAuth("x", opdsTestPassword)
		req.Header.Set("User-Agent", agent)
		rec := httptest.NewRecorder()
		fx.handler.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		kind := rec.Header().Get("Content-Type")
		file := fmt.Sprintf("%03d.xml", len(seen))
		if strings.HasPrefix(kind, "application/opensearchdescription+xml") {
			file = fmt.Sprintf("%03d.osd", len(seen))
		}
		if err := os.WriteFile(filepath.Join(dir, file), rec.Body.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(index, "%s\t%s\n", file, host+path)
		if strings.HasSuffix(file, ".osd") {
			continue
		}
		*feeds = append(*feeds, file)
		if !strings.HasPrefix(kind, "application/atom+xml;profile=opds-catalog;kind=") {
			t.Errorf("%s: %s", path, kind)
		}
		f := parseFeed(t, rec.Body.String())
		abs := func(l *atomLink) string {
			if l == nil {
				return ""
			}
			if u, err := url.Parse(l.Href); err != nil || !strings.HasPrefix(u.Path, "/") {
				t.Errorf("%s: link %q", path, l.Href)
			}
			return host + l.Href
		}
		rel := func(e atomEntry, rel string) string { return abs(e.link(rel)) }
		all := atomEntry{Links: f.Links}
		rf := readerFeed{URL: host + path, Title: f.Title, Next: rel(all, "next"), Previous: rel(all, "previous"), Search: host + "/opds/search?q=QUERY"}
		links := f.Links
		for _, e := range f.Entries {
			links = append(links, e.Links...)
			re := readerEntry{Title: e.Title, Browse: rel(e, "subsection") + rel(e, "http://opds-spec.org/sort/new"), Download: rel(e, "http://opds-spec.org/acquisition"),
				Stream: rel(e, "http://vaemendis.net/opds-pse/stream"), Cover: rel(e, "http://opds-spec.org/image"), Thumb: rel(e, "http://opds-spec.org/image/thumbnail")}
			if l := e.link("http://vaemendis.net/opds-pse/stream"); l != nil {
				re.Count, _ = strconv.Atoi(l.Count)
				re.Last, _ = strconv.Atoi(l.LastRead)
			}
			rf.Entries = append(rf.Entries, re)
		}
		for _, l := range links {
			// What a feed says about a link has to be what is there.
			if strings.HasPrefix(l.Type, "application/atom+xml") || strings.HasPrefix(l.Type, "application/opensearch") {
				todo = append(todo, l.Href)
				if l.Rel == "self" && kind != l.Type+";charset=utf-8" {
					t.Errorf("%s is %s, and says %s", path, kind, l.Type)
				}
			}
		}
		out = append(out, rf)
	}
	return out
}

// addAwkwardSeries is what goes wrong in a feed: signs that mean something in
// XML and in addresses, other scripts, marks no XML can hold, no number at all.
func addAwkwardSeries(t *testing.T, st *store.Store) {
	t.Helper()
	name := `<b>R&B</b> "Tom & Jerry's" 100% #1? ]]> 電撃 🦇 é/ñ;`
	if err := st.UpsertSeries(store.Series{ID: "awkward", Name: name, FolderPath: "/x/awkward", IssueCount: 4,
		Writer: `O'Neil & Sons; "Doc" <Smith>, 手塚治虫`, Publisher: "A+B/C & D?", Year: 1999}); err != nil {
		t.Fatal(err)
	}
	var issues []store.Issue
	for i, file := range []string{"a & b #1.cbz", "½ <2>.cbr", "bell\x07 and\ttab.pdf", "100%.cb7"} {
		id := store.PathToID("awkward/" + file)
		issues = append(issues, store.Issue{ID: id, SeriesID: "awkward", Filename: file, Number: []string{"1", "½", "", "-1"}[i], Position: i})
	}
	if err := st.ReplaceIssues("awkward", issues); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertIssueEnrichment(store.IssueEnrichment{IssueID: issues[0].ID, VineID: 1, Title: "One & <Only>",
		Summary: `<p>Said "so" &amp; left.<br>Then <a href="x?a=1&b=2">back</a></p>` + "\x00\x0b"}); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{issues[0].ID, issues[1].ID, issues[2].ID, shelfComic("batman", 2016, 1), shelfComic("batman", 2016, 101), shelfComic("saga", 2012, 1)} {
		if err := st.UpsertProgress(store.Progress{ComicID: id, CurrentPage: i, TotalPages: 5}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.CreateCollection("Empty", "", ""); err != nil {
		t.Fatal(err)
	}
}

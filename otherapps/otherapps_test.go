package otherapps

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func yacLibrary(t *testing.T, schema string, rows ...string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "library.ydb")
	db, err := sql.Open("sqlite3", file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range append([]string{schema}, rows...) {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	return file
}

func TestReadYACReader(t *testing.T) {
	sum := strings.Repeat("aB", 20)
	file := yacLibrary(t, yacSchema,
		`INSERT INTO comic_info (id, hash, numPages, currentPage, read, hasBeenOpened, lastTimeOpened, series, number, comicVineID) VALUES
			(1, '`+sum+`1234', 22, 22, 1, 1, 1700000000, 'Saga', '1', '4711'),
			(2, 'x2', 30, 12, 0, 1, 1700000100, NULL, NULL, NULL),
			(3, 'x3', 30, 1, 0, 1, 1700000200, NULL, NULL, NULL), -- flagged as the next one, not read
			(4, 'x4', NULL, 1, 1, 0, NULL, NULL, NULL, NULL),
			(5, 'x5', 10, 1, 0, 0, NULL, NULL, NULL, NULL)`,
		`INSERT INTO comic (id, parentId, comicInfoId, fileName, path) VALUES (1,1,1,'Saga 001.cbz','/Image/Saga/Saga 001.cbz'), (2,1,2,'b.cbz','/b.cbz'),
			(3,1,3,'c.cbz','/c.cbz'), (4,1,4,'d.cbz','/d.cbz'), (5,1,5,'e.cbz','/e.cbz')`)
	lib, err := Read(file)
	if err != nil {
		t.Fatal(err)
	}
	want := &Library{App: YACReader, All: 5, Comics: []Comic{
		{Path: "Image/Saga/Saga 001.cbz", Size: 1234, Hash: strings.ToLower(sum), Series: "Saga", Number: "1", VineID: 4711, Pages: 22, Page: 21, Read: true, At: time.Unix(1700000000, 0)},
		{Path: "b.cbz", Pages: 30, Page: 11, At: time.Unix(1700000100, 0)},
		{Path: "d.cbz", Read: true},
	}}
	if !reflect.DeepEqual(lib, want) {
		t.Errorf("got  %+v\nwant %+v", lib, want)
	}

	// Version 7 had neither the time nor the series.
	old := yacLibrary(t, `CREATE TABLE comic_info (id INTEGER PRIMARY KEY, numPages INTEGER, hash TEXT, read BOOLEAN, currentPage INTEGER);
		CREATE TABLE comic (id INTEGER PRIMARY KEY, parentId INTEGER, comicInfoId INTEGER, fileName TEXT, path TEXT)`,
		`INSERT INTO comic_info VALUES (1, 9, 'h', 0, 4)`, `INSERT INTO comic VALUES (1, 1, 1, 'a.cbr', '/a.cbr')`)
	lib, err = Read(old)
	if err != nil || len(lib.Comics) != 1 || lib.Comics[0].Page != 3 || !lib.Comics[0].At.IsZero() {
		t.Errorf("%+v %v", lib, err)
	}
}

const rackDB = `<?xml version="1.0" encoding="utf-8"?>
<ComicDatabase xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" Id="ab">
  <Books>
    <Book Id="1" File="D:\Comics\Saga\Saga 001.cbz">
      <Series>Saga</Series><Number>1</Number><PageCount>22</PageCount>
      <Summary>bad &#x1F; and &#31; here &amp; there</Summary>
      <Pages><Page Image="0" /></Pages>
      <Added>2020-01-01T10:00:00+01:00</Added><Opened>2021-03-04T21:15:33.1234567+01:00</Opened>
      <CurrentPage>3</CurrentPage><LastPageRead>20</LastPageRead><FileSize>1000</FileSize>
    </Book>
    <Book Id="2" File="D:\Comics\Saga\Saga 002.cbz"><PageCount>22</PageCount><Opened>2021-03-04T21:15:33</Opened><CurrentPage>4</CurrentPage><LastPageRead>7</LastPageRead></Book>
    <Book Id="3" File="D:\Comics\Saga\Saga 003.cbz"><PageCount>22</PageCount><LastPageRead>9</LastPageRead></Book>
    <Book Id="4" File="D:\Comics\Saga\Saga 004.cbz"><PageCount>22</PageCount><Opened>2021-03-04T21:15:33</Opened></Book>
    <Book Id="5"><PageCount>1</PageCount><LastPageRead>1</LastPageRead></Book>
  </Books>
  <ComicLists><Item><Name>x</Name><Books><Book>1</Book></Books></Item></ComicLists>
</ComicDatabase>`

func TestReadComicRack(t *testing.T) {
	want := &Library{App: ComicRack, All: 5, Comics: []Comic{
		{Path: "D:/Comics/Saga/Saga 001.cbz", Size: 1000, Series: "Saga", Number: "1", Pages: 22, Page: 3, Read: true, At: time.Date(2021, 3, 4, 20, 15, 33, 123456700, time.UTC)},
		{Path: "D:/Comics/Saga/Saga 002.cbz", Pages: 22, Page: 4, At: time.Date(2021, 3, 4, 21, 15, 33, 0, time.Local)},
		{Path: "D:/Comics/Saga/Saga 003.cbz", Pages: 22, Page: 9},
	}}
	dir := t.TempDir()
	plain, zipped := filepath.Join(dir, "ComicDb.xml"), filepath.Join(dir, "backup.zip")
	os.WriteFile(plain, append([]byte{0xEF, 0xBB, 0xBF}, rackDB...), 0o644)
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	w, _ := zw.Create(`Config\ComicDb.xml`)
	w.Write([]byte(rackDB))
	zw.Close()
	os.WriteFile(zipped, b.Bytes(), 0o644)
	for _, file := range []string{plain, zipped} {
		lib, err := Read(file)
		if err != nil {
			t.Fatal(file, err)
		}
		for i := range lib.Comics {
			if at := lib.Comics[i].At; i < len(want.Comics) && at.Equal(want.Comics[i].At) {
				lib.Comics[i].At = want.Comics[i].At // the same moment in another zone
			}
		}
		if !reflect.DeepEqual(lib, want) {
			t.Errorf("%s\ngot  %+v\nwant %+v", file, lib, want)
		}
	}
}

func TestWhatIsNoLibraryIsRefused(t *testing.T) {
	dir := t.TempDir()
	other, _ := os.ReadFile(yacLibrary(t, `CREATE TABLE a (b)`))
	yac, _ := os.ReadFile(yacLibrary(t, yacSchema))
	for name, b := range map[string][]byte{
		"empty": nil, "text": []byte("hello"), "a list": []byte(`<ReadingList><Books/></ReadingList>`),
		"cut off": []byte(rackDB[:900]), "another database": other, "half a database": yac[:len(yac)/2],
		"a zip": []byte("PK\x03\x04 and no more"),
	} {
		file := filepath.Join(dir, "f")
		os.WriteFile(file, b, 0o644)
		var p Problem
		if lib, err := Read(file); !errors.As(err, &p) {
			t.Errorf("%s: %+v %v", name, lib, err)
		}
	}
}

func TestReadList(t *testing.T) {
	const list = `<?xml version="1.0" encoding="utf-8"?>
<ReadingList xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
  <Name>Infinity &amp;amp; more</Name><NumIssues>3</NumIssues>
  <Books>
    <Book Series="Infinity&amp;#44; Inc." Number=" 1 " Volume="1984" Year="1984" Format="Annual"><Id>00</Id><FileName>Infinity 001</FileName></Book>
    <Book Series="B" Number="2"><Database Name="cv" Series="18" Issue="99" /></Book>
    <Book Series="C" Number="3" Volume="-1" Year="-1"><Id>00</Id></Book>
  </Books>
  <Matchers />
</ReadingList>`
	want := &List{Name: "Infinity & more", Books: []Book{
		{Series: "Infinity, Inc.", Number: "1", Volume: 1984, Year: 1984, Format: "Annual", File: "Infinity 001"},
		{Series: "B", Number: "2", VineID: 99}, {Series: "C", Number: "3"}}}
	u := utf16.Encode([]rune(strings.Replace(list, "utf-8", "utf-16", 1)))
	wide := []byte{0xFF, 0xFE}
	for _, c := range u {
		wide = binary.LittleEndian.AppendUint16(wide, c)
	}
	for _, b := range [][]byte{[]byte(list), wide} {
		got, err := ReadList(bytes.NewReader(b), "x.cbl")
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%v\ngot  %+v\nwant %+v", err, got, want)
		}
	}
	got, err := ReadList(strings.NewReader("<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><ReadingList><Name>\xC9clair</Name><Books><Book Series=\"A\" Number=\"1\"/></Books></ReadingList>"), "")
	if err != nil || got.Name != "Éclair" {
		t.Errorf("%+v %v", got, err)
	}
	got, err = ReadList(strings.NewReader(`{"listDetails":{}, "issueList":[{"seriesName":"Nova","issueNumber":2,"seriesStartYear":"2007","issueCoverDate":"2007-06-01","id":[{"name":"cv","series":"1","issue":"5"}]}]}`), "My List.cbl")
	if want := (&List{Name: "My List", Books: []Book{{Series: "Nova", Number: "2", Volume: 2007, Year: 2007, VineID: 5}}}); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v %v", got, err)
	}
	for name, s := range map[string]string{"smart": `<ReadingList><Books/><Matchers><ComicBookMatcher/></Matchers></ReadingList>`, "empty": `<ReadingList><Books/></ReadingList>`,
		"cut": list[:400], "text": "x", "json": "{}", "other": "<a/>"} {
		var p Problem
		if _, err := ReadList(strings.NewReader(s), ""); !errors.As(err, &p) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestFind(t *testing.T) {
	x := NewIndex([]Ours{
		{ID: "a1", Path: "Image/Saga/Saga 001.cbz", Size: 100, Pages: 22, Series: []string{"Saga"}, Number: "1"},
		{ID: "a2", Path: "Image/Saga/002.cbz", Size: 200, Pages: 23, Series: []string{"Saga"}, Number: "2"},
		{ID: "b2", Path: "DC/Bone/002.cbz", Size: 300, Pages: 24, Series: []string{"Bone"}, Number: "2"},
		{ID: "c1", Path: "DC/Annuals/001.cbz", Size: 400, Pages: 40, Series: []string{"Annuals"}, Number: "1"},
		{ID: "d1", Path: "Éclair/Éclair 001.cbz", Size: 500, Pages: 50, Series: []string{"Éclair"}, Number: "1", VineID: 7},
		{ID: "e1", Path: "A/Twin 1.cbz", Size: 600, Pages: 60, Series: []string{"Twin"}, Number: "1"},
		{ID: "e2", Path: "B/Twin 1.cbz", Size: 600, Pages: 60, Series: []string{"Twin"}, Number: "1"},
	})
	for name, c := range map[string]struct {
		c    Comic
		id   string
		is   Found
		hash bool
	}{
		"same folders, was a CBR":        {Comic{Path: "D:/Comics/Image/Saga/Saga 001.cbr", Size: 9, Pages: 22}, "a1", One, false},
		"a number only, by its folder":   {Comic{Path: "Saga/002.cbz"}, "a2", One, false},
		"accents and capitals":           {Comic{Path: "ECLAIR/e\u0301clair 001.CBZ"}, "d1", One, false},
		"another series' Annuals":        {Comic{Path: "Marvel/Annuals/001.cbz", Size: 1, Pages: 33}, "", None, false},
		"that Annuals, of another app":   {Comic{Path: "Old/Annuals/001.cbz", Size: 1, Pages: 40}, "c1", One, false},
		"another folder, the same size":  {Comic{Path: "New/Saga 001.cbz", Size: 100}, "a1", One, false},
		"another folder, another comic":  {Comic{Path: "Saga 1990/Saga 001.cbz", Size: 7, Pages: 30}, "", None, false},
		"only the name is known":         {Comic{Path: "x/Saga 001.cbz"}, "", None, false},
		"renamed, the same bytes":        {Comic{Path: "x/y.cbz", Size: 300, Hash: "h"}, "b2", One, true},
		"renamed, other bytes":           {Comic{Path: "x/y.cbz", Size: 300, Hash: "h"}, "", None, false},
		"renamed, size, pages, number":   {Comic{Path: "x/y.cbz", Size: 300, Pages: 24, Number: "002"}, "b2", One, false},
		"the issue ComicVine calls 7":    {Comic{Path: "x/y.cbz", Pages: 50, VineID: 7}, "d1", One, false},
		"that issue with other pages":    {Comic{Path: "x/y.cbz", Pages: 51, VineID: 7}, "", None, false},
		"series, number and pages":       {Comic{Path: "x/y.cbz", Pages: 24, Series: "Bone", Number: "2"}, "b2", One, false},
		"one of two that are all alike":  {Comic{Path: "C/Twin 1.cbz", Size: 600}, "", Unclear, false},
		"one of two, and its folder too": {Comic{Path: "B/Twin 1.cbz", Size: 600}, "e2", One, false},
	} {
		o, is := x.Find(c.c, func(string) bool { return c.hash })
		if is != c.is || is == One && o.ID != c.id {
			t.Errorf("%s: %q %v", name, o.ID, is)
		}
	}
}

func TestFindBook(t *testing.T) {
	x := NewIndex([]Ours{
		{ID: "old", Path: "Saga (1990)/1.cbz", Series: []string{"Saga"}, Number: "1", StartYear: 1990, Year: 1990},
		{ID: "new", Path: "Saga (2012)/1.cbz", Series: []string{"Saga"}, Number: "1", StartYear: 2012, Year: 2012, VineID: 5},
		{ID: "ann", Path: "Saga Annual/1.cbz", Series: []string{"Saga"}, Number: "1", StartYear: 2012, Annual: true},
		{ID: "bm", Path: "Batman/12.cbz", Series: []string{"Batman", "", "The Batman"}, Number: "12", Year: 2017},
		{ID: "u1", Path: "a/U 1.cbz", Series: []string{"U"}, Number: "1"},
		{ID: "u2", Path: "b/U 1.cbz", Series: []string{"U"}, Number: "1"},
	})
	for name, c := range map[string]struct {
		b  Book
		id string
		is Found
	}{
		"by the year it began":  {Book{Series: "Saga", Number: "1", Volume: 2012}, "new", One},
		"by its own year":       {Book{Series: "saga", Number: "001", Year: 1990}, "old", One},
		"two fit":               {Book{Series: "Saga", Number: "1"}, "", Unclear},
		"the annual":            {Book{Series: "Saga Annual", Number: "1", Format: "Annual"}, "", None},
		"the annual, by format": {Book{Series: "Saga", Number: "1", Format: "Annual"}, "ann", One},
		"by ComicVine's number": {Book{Series: "Anything", Number: "9", VineID: 5}, "new", One},
		"another series":        {Book{Series: "Saga", Number: "1", Volume: 2001}, "", None},
		"volume 2 says nothing": {Book{Series: "Batman", Number: "12", Volume: 2, Year: 2016}, "bm", One},
		"years apart":           {Book{Series: "Batman", Number: "12", Year: 1943}, "", None},
		"another number":        {Book{Series: "Batman", Number: "13"}, "", None},
		"two in other folders":  {Book{Series: "U", Number: "1"}, "", Unclear},
		"by the file's name":    {Book{Number: "12", File: "12"}, "bm", One},
	} {
		o, is := x.FindBook(c.b)
		if is != c.is || is == One && o.ID != c.id {
			t.Errorf("%s: %q %v", name, o.ID, is)
		}
	}
}

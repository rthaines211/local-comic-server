package metadata

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

func TestParseComicInfo(t *testing.T) {
	xml := []byte(`<?xml version="1.0" encoding="utf-8"?>
<ComicInfo>
  <Title>Test Issue</Title>
  <Series>Test Series</Series>
  <Number>1</Number>
  <Writer>Test Writer</Writer>
  <Penciller>Test Artist</Penciller>
  <Summary>A test comic.</Summary>
  <PageCount>3</PageCount>
</ComicInfo>`)

	info, err := ParseComicInfo(xml)
	if err != nil {
		t.Fatalf("ParseComicInfo failed: %v", err)
	}
	if info.Title != "Test Issue" {
		t.Errorf("expected title 'Test Issue', got %q", info.Title)
	}
	if info.Series != "Test Series" {
		t.Errorf("expected series 'Test Series', got %q", info.Series)
	}
	if info.Number != "1" {
		t.Errorf("expected number '1', got %q", info.Number)
	}
	if info.Writer != "Test Writer" {
		t.Errorf("expected writer 'Test Writer', got %q", info.Writer)
	}
	if info.Penciller != "Test Artist" {
		t.Errorf("expected penciller 'Test Artist', got %q", info.Penciller)
	}
	if info.Summary != "A test comic." {
		t.Errorf("expected summary 'A test comic.', got %q", info.Summary)
	}
	if info.PageCount != 3 {
		t.Errorf("expected page count 3, got %d", info.PageCount)
	}
}

func TestParseComicInfoNil(t *testing.T) {
	info, err := ParseComicInfo(nil)
	if err != nil {
		t.Fatalf("ParseComicInfo(nil) should not error: %v", err)
	}
	if info.Title != "" {
		t.Error("expected empty info for nil input")
	}
}

func TestParseComicInfoPartial(t *testing.T) {
	xml := []byte(`<ComicInfo><Title>Only Title</Title></ComicInfo>`)
	info, err := ParseComicInfo(xml)
	if err != nil {
		t.Fatal(err)
	}
	if info.Title != "Only Title" {
		t.Errorf("expected 'Only Title', got %q", info.Title)
	}
	if info.Series != "" {
		t.Errorf("expected empty series, got %q", info.Series)
	}
}

func TestParseComicInfoFullFields(t *testing.T) {
	xml := []byte(`<?xml version="1.0"?>
<ComicInfo>
  <Title>Batman #1</Title>
  <Series>Batman</Series>
  <Number>1</Number>
  <Writer>Tom King</Writer>
  <Penciller>David Finch</Penciller>
  <Publisher>DC Comics</Publisher>
  <Genre>Superhero, Action, Crime</Genre>
  <Year>2016</Year>
  <Summary>A new era begins.</Summary>
  <PageCount>24</PageCount>
</ComicInfo>`)

	info, err := ParseComicInfo(xml)
	if err != nil {
		t.Fatal(err)
	}
	if info.Publisher != "DC Comics" {
		t.Errorf("publisher: got %q, want %q", info.Publisher, "DC Comics")
	}
	if info.Genre != "Superhero, Action, Crime" {
		t.Errorf("genre: got %q, want %q", info.Genre, "Superhero, Action, Crime")
	}
	if info.Year != 2016 {
		t.Errorf("year: got %d, want %d", info.Year, 2016)
	}
}

func TestParseComicInfoMissingNewFields(t *testing.T) {
	xml := []byte(`<?xml version="1.0"?>
<ComicInfo>
  <Title>Old Comic</Title>
  <Writer>Frank Miller</Writer>
</ComicInfo>`)

	info, err := ParseComicInfo(xml)
	if err != nil {
		t.Fatal(err)
	}
	if info.Publisher != "" {
		t.Errorf("publisher: got %q, want empty", info.Publisher)
	}
	if info.Genre != "" {
		t.Errorf("genre: got %q, want empty", info.Genre)
	}
	if info.Year != 0 {
		t.Errorf("year: got %d, want 0", info.Year)
	}
}

func TestParseComicInfoNilData(t *testing.T) {
	info, err := ParseComicInfo(nil)
	if err != nil {
		t.Fatal(err)
	}
	if info.Publisher != "" || info.Genre != "" || info.Year != 0 {
		t.Errorf("expected zero values for nil input, got %+v", info)
	}
}

func TestParseComicInfoChapters(t *testing.T) {
	xml := []byte(`<?xml version="1.0"?>
<ComicInfo>
  <Title>Collected</Title>
  <PageCount>10</PageCount>
  <Pages>
    <Page Image="0" Bookmark="Chapter One"/>
    <Page Image="1"/>
    <Page Image="4" Bookmark="Chapter Two"/>
  </Pages>
</ComicInfo>`)
	info, err := ParseComicInfo(xml)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Chapters) != 2 {
		t.Fatalf("expected 2 chapters, got %d", len(info.Chapters))
	}
	if info.Chapters[0].Page != 0 || info.Chapters[0].Title != "Chapter One" {
		t.Errorf("chapter 0: got %+v", info.Chapters[0])
	}
	if info.Chapters[1].Page != 4 || info.Chapters[1].Title != "Chapter Two" {
		t.Errorf("chapter 1: got %+v", info.Chapters[1])
	}
}

func TestParseComicInfoNoChapters(t *testing.T) {
	xml := []byte(`<ComicInfo><Title>Floppy</Title><PageCount>22</PageCount></ComicInfo>`)
	info, err := ParseComicInfo(xml)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Chapters) != 0 {
		t.Errorf("expected no chapters, got %d", len(info.Chapters))
	}
}

func TestParseComicInfoEncodings(t *testing.T) {
	const doc = `<?xml version="1.0" encoding="%s"?><ComicInfo><Title>Astérix “à”</Title><Writer>René</Writer></ComicInfo>`
	const latin = `<?xml version="1.0" encoding="%s"?><ComicInfo><Title>Astérix à</Title><Writer>René</Writer></ComicInfo>`
	utf16 := func(e unicode.Endianness, b unicode.BOMPolicy) encoding.Encoding { return unicode.UTF16(e, b) }
	for _, c := range []struct {
		name, says, doc string
		enc             encoding.Encoding
		sure            bool
	}{
		{"latin 1", "ISO-8859-1", latin, charmap.ISO8859_1, true},
		{"windows 1252", "windows-1252", doc, charmap.Windows1252, true},
		{"utf 16 le", "utf-16", doc, utf16(unicode.LittleEndian, unicode.UseBOM), true},
		{"utf 16 be", "UTF-16", doc, utf16(unicode.BigEndian, unicode.UseBOM), true},
		{"utf 16 le, no mark", "utf-16", doc, utf16(unicode.LittleEndian, unicode.IgnoreBOM), true},
		{"utf 16 be, no mark", "utf-16", doc, utf16(unicode.BigEndian, unicode.IgnoreBOM), true},
		{"utf 8 with mark", "utf-8", doc, unicode.UTF8BOM, true},
		{"says utf 16, is utf 8", "utf-16", doc, encoding.Nop, true},
		{"says latin 1, is utf 8", "iso-8859-1", doc, encoding.Nop, true},
		{"says utf 8, is latin 1", "utf-8", latin, charmap.ISO8859_1, false},
	} {
		data, err := c.enc.NewEncoder().Bytes([]byte(fmt.Sprintf(c.doc, c.says)))
		if err != nil {
			t.Fatal(err)
		}
		want := "Astérix à"
		if c.doc == doc {
			want = "Astérix “à”"
		}
		info, err := ParseComicInfo(data)
		if err != nil || info.Title != want || info.Writer != "René" {
			t.Errorf("%s: %+v, %v", c.name, info, err)
		}
		out, err := UpdateComicInfo(data, &ComicInfo{Number: "7"})
		if (err == nil) != c.sure {
			t.Errorf("%s: writing: %v", c.name, err)
		}
		if err != nil {
			continue
		}
		if info, err := ParseComicInfo(out); err != nil || info.Title != want || info.Number != "7" || !utf8.Valid(out) {
			t.Errorf("%s: written: %s, %v", c.name, out, err)
		}
	}
	if _, err := ParseComicInfo([]byte("<?xml version='1.0' encoding='klingon'?><ComicInfo><Title>\xe9</Title></ComicInfo>")); err == nil {
		t.Error("an unknown encoding was read")
	}
}

func TestParseComicInfoKeepsTheGoodFields(t *testing.T) {
	info, err := ParseComicInfo([]byte(`<ComicInfo><Title>Tom & Jerry&nbsp;1</Title><Year>2016?</Year><Month> 3 </Month><Day>-1</Day>
<PageCount>many</PageCount><Summary>a&#x1F;b` + "\x0b" + `c &#233;&#xD800;</Summary><Writer>W</Writer>
<Pages><Page Image="x" Bookmark="Bad"/><Page Image="4" Bookmark="Good" ImageSize="big"/></Pages></ComicInfo>`))
	if err != nil {
		t.Fatal(err)
	}
	if info.Title != "Tom & Jerry\u00a01" || info.Year != 0 || info.Month != 3 || info.Day != 0 || info.PageCount != 0 ||
		info.Summary != "abc é" || info.Writer != "W" {
		t.Errorf("%+v", info)
	}
	if len(info.Chapters) != 1 || info.Chapters[0] != (Chapter{4, "Good"}) {
		t.Errorf("chapters %+v", info.Chapters)
	}
	if _, err := ParseComicInfo([]byte("<ComicInfo><Title>Cut o")); err == nil {
		t.Error("a file cut short was read")
	}
}

func TestUpdateComicInfoChangesOnlyWhatIsSet(t *testing.T) {
	const old = `<?xml version="1.0" encoding="UTF-8"?>
<!-- made by hand -->
<ComicInfo xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:schemaLocation="a b">
  <Title>Old &amp; worn</Title>
  <Year>2016?</Year>
  <Writer />
  <Notes>keep   <![CDATA[<me>]]></Notes>
  <Count xsi:nil="true" />
  <x:Series xmlns:x="other">theirs</x:Series>
  <Pages>
    <Page Image="0" Type="FrontCover" ImageSize="123" ImageWidth="10" Key="k"/>
    <Page Image="1" Bookmark="One" DoublePage="true"><Title>inside</Title></Page>
  </Pages>
</ComicInfo>
`
	want := strings.NewReplacer("Old &amp; worn", "New &lt;1&gt;", "<Writer />", "<Writer>W</Writer>",
		"\n</ComicInfo>", "\n  <Series>S</Series>\n  <PageCount>2</PageCount>\n</ComicInfo>").Replace(old)
	got, err := UpdateComicInfo([]byte(old), &ComicInfo{Title: "New <1>", Series: "S", Writer: "W", PageCount: 2})
	if err != nil || string(got) != want {
		t.Errorf("%v\n%s", err, got)
	}
	if again, err := UpdateComicInfo(got, &ComicInfo{Title: "New <1>", Series: "S", Writer: "W", PageCount: 2}); err != nil || string(again) != want {
		t.Errorf("a second time: %v\n%s", err, again)
	}
	for _, empty := range []string{"", " \n", "<ComicInfo/>", "<ComicInfo></ComicInfo>", "<?xml version='1.0'?>"} {
		got, err := UpdateComicInfo([]byte(empty), &ComicInfo{Title: "T", Year: 1999})
		if err != nil {
			t.Errorf("%q: %v", empty, err)
			continue
		}
		if info, err := ParseComicInfo(got); err != nil || info.Title != "T" || info.Year != 1999 {
			t.Errorf("%q: %s, %v", empty, got, err)
		}
	}
}

func TestUpdateComicInfoRefusesWhatItCantRead(t *testing.T) {
	for _, old := range []string{
		"<ComicInfo><Title>Cut o",
		"<ComicInfo><Title>Tom & Jerry</Title></ComicInfo>",
		"<ComicInfo><Title>a</Writer></ComicInfo>",
		"<ComicInfo><Title>a</Title></ComicInfo><ComicInfo></ComicInfo>",
		"<ComicInfo><Title>a\x0b</Title></ComicInfo>",
		"<ComicInfo><Title>Ast\xe9rix</Title></ComicInfo>",
		"<comet><title>a</title></comet>",
		"just words",
		"\x00\x00\x00\x00",
	} {
		if got, err := UpdateComicInfo([]byte(old), &ComicInfo{Title: "T"}); err == nil {
			t.Errorf("%q became %s", old, got)
		}
	}
}

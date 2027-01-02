package server

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rthaines211/gutter-server/store"
)

// HandleLibraryTable answers with every comic as an Excel workbook, which Numbers
// opens too. A CSV would do for less, but there "1/2" and "3-4" turn into dates, and
// accents into other letters in Excel.
func (s *Server) HandleLibraryTable(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Store.ListTable()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	all, err := s.Store.ListSeries()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	extras, series := s.enrichmentExtras(), map[string]store.Series{}
	for _, sr := range all {
		series[sr.ID] = mergeSeries(sr, extras[sr.ID])
	}
	store.SortTable(rows, func(a, b *store.TableRow) int {
		if c := strings.Compare(strings.ToLower(a.Series), strings.ToLower(b.Series)); c != 0 {
			return c
		}
		return strings.Compare(a.SeriesID, b.SeriesID)
	})
	table := [][]string{{"Series", "Issue", "Title", "Date", "Writer", "Match", "Publisher", "Read", "File"}}
	for _, row := range rows {
		writer := row.Writer
		if writer == "" {
			writer = series[row.SeriesID].Writer
		}
		read := ""
		switch {
		case row.Pages > 0 && row.Page >= row.Pages:
			read = "Yes"
		case row.Pages > 0:
			read = "Page " + strconv.Itoa(row.Page+1) + " of " + strconv.Itoa(row.Pages)
		}
		table = append(table, []string{row.Series, row.Number, row.Title, row.Date, writer, row.Match, series[row.SeriesID].Publisher, read, row.File})
	}
	sendXLSX(w, "Comics.xlsx", sheet{"Comics", table, []int{32, 8, 32, 12, 28, 40, 20, 14, 48}, []int{1}})
}

// sendXLSX answers with sheets as a workbook called name.
func sendXLSX(w http.ResponseWriter, name string, sheets ...sheet) {
	var file bytes.Buffer // whole before it's sent, so that no half table is saved
	if err := writeXLSX(&file, sheets); err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", saveAs(name))
	w.Header().Set("Content-Length", strconv.Itoa(file.Len()))
	_, _ = file.WriteTo(w)
}

// wholeNumber is a number that is written as itself, so 007 stays text.
var wholeNumber = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})$`)

// sheet is one page of a workbook, the first of rows its head. Cells are text, which
// nothing runs or makes a date of, but for whole numbers in the columns numbers.
type sheet struct {
	name    string
	rows    [][]string
	widths  []int
	numbers []int
}

func writeXLSX(w io.Writer, sheets []sheet) error {
	z := zip.NewWriter(w)
	part := func(name, body string) error {
		f, err := z.Create(name)
		if err == nil {
			_, err = io.WriteString(f, xml.Header+body)
		}
		return err
	}
	const (
		office = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
		main   = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
		pack   = "http://schemas.openxmlformats.org/package/2006/"
		kind   = "application/vnd.openxmlformats-officedocument.spreadsheetml."
	)
	var types, list, links string
	for i, sh := range sheets {
		n := strconv.Itoa(i + 1)
		types += `<Override PartName="/xl/worksheets/sheet` + n + `.xml" ContentType="` + kind + `worksheet+xml"/>`
		list += `<sheet name="` + sh.name + `" sheetId="` + n + `" r:id="rId` + n + `"/>`
		links += `<Relationship Id="rId` + n + `" Type="` + office + `/worksheet" Target="worksheets/sheet` + n + `.xml"/>`
	}
	styles, texts := strconv.Itoa(len(sheets)+1), strconv.Itoa(len(sheets)+2)
	for _, p := range [][2]string{
		{"[Content_Types].xml", `<Types xmlns="` + pack + `content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="` + kind + `sheet.main+xml"/>` +
			types +
			`<Override PartName="/xl/styles.xml" ContentType="` + kind + `styles+xml"/>` +
			`<Override PartName="/xl/sharedStrings.xml" ContentType="` + kind + `sharedStrings+xml"/></Types>`},
		{"_rels/.rels", `<Relationships xmlns="` + pack + `relationships"><Relationship Id="rId1" Type="` + office + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<workbook xmlns="` + main + `" xmlns:r="` + office + `"><sheets>` + list + `</sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="` + pack + `relationships">` +
			links +
			`<Relationship Id="rId` + styles + `" Type="` + office + `/styles" Target="styles.xml"/>` +
			`<Relationship Id="rId` + texts + `" Type="` + office + `/sharedStrings" Target="sharedStrings.xml"/></Relationships>`},
		{"xl/styles.xml", `<styleSheet xmlns="` + main + `">` +
			`<fonts count="2"><font><sz val="11"/><name val="Helvetica Neue"/></font><font><b/><sz val="11"/><name val="Helvetica Neue"/></font></fonts>` +
			`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` +
			`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
			`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
			`<cellXfs count="3"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
			`<xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/>` +
			`<xf numFmtId="49" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/></cellXfs>` +
			`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`},
	} {
		if err := part(p[0], p[1]); err != nil {
			return err
		}
	}

	shared := sharedTexts{at: map[string]int{}}
	for i, sh := range sheets {
		if err := part("xl/worksheets/sheet"+strconv.Itoa(i+1)+".xml", sh.xml(main, &shared)); err != nil {
			return err
		}
	}
	if err := part("xl/sharedStrings.xml", `<sst xmlns="`+main+`" count="`+strconv.Itoa(shared.cells)+`" uniqueCount="`+strconv.Itoa(len(shared.at))+`">`+shared.xml.String()+`</sst>`); err != nil {
		return err
	}
	return z.Close()
}

// sharedTexts holds each text of a workbook once.
type sharedTexts struct {
	at    map[string]int
	cells int
	xml   strings.Builder
}

func (t *sharedTexts) add(text string) int {
	n, ok := t.at[text]
	if !ok {
		n = len(t.at)
		t.at[text] = n
		t.xml.WriteString(`<si><t xml:space="preserve">`)
		_ = xml.EscapeText(&t.xml, []byte(cellText(text))) // a strings.Builder never fails
		t.xml.WriteString(`</t></si>`)
	}
	t.cells++
	return n
}

func (sh sheet) xml(main string, shared *sharedTexts) string {
	var b strings.Builder
	last := string(rune('A' + len(sh.rows[0]) - 1))
	size := last + strconv.Itoa(len(sh.rows))
	b.WriteString(`<worksheet xmlns="` + main + `"><dimension ref="A1:` + size + `"/><sheetViews><sheetView workbookViewId="0">` +
		`<pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews><cols>`)
	for i, w := range sh.widths {
		n := strconv.Itoa(i + 1)
		b.WriteString(`<col min="` + n + `" max="` + n + `" width="` + strconv.Itoa(w) + `" customWidth="1"/>`)
	}
	b.WriteString(`</cols><sheetData>`)
	for y, row := range sh.rows {
		line := strconv.Itoa(y + 1)
		b.WriteString(`<row r="` + line + `">`)
		for x, text := range row {
			if text == "" {
				continue
			}
			b.WriteString(`<c r="` + string(rune('A'+x)) + line + `"`)
			if y > 0 && slices.Contains(sh.numbers, x) && wholeNumber.MatchString(text) {
				b.WriteString(`><v>` + text + `</v></c>`)
				continue
			}
			style := "2"
			if y == 0 {
				style = "1"
			}
			b.WriteString(` s="` + style + `" t="s"><v>` + strconv.Itoa(shared.add(text)) + `</v></c>`)
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</sheetData><autoFilter ref="A1:` + size + `"/></worksheet>`)
	return b.String()
}

// cellText is text as a cell can hold it: Excel refuses a file with a longer one.
func cellText(s string) string {
	const most = 32767
	s = strings.ToValidUTF8(s, "\uFFFD")
	if utf8.RuneCountInString(s) > most/2 { // of UTF-16, where a letter can take two
		s = string([]rune(s)[:most/2])
	}
	return s
}

package server

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"net/http"
	"regexp"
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
	var file bytes.Buffer // whole before it's sent, so that no half table is saved
	if err := writeXLSX(&file, table, []int{32, 8, 32, 12, 28, 40, 20, 14, 48}, 1); err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", saveAs("Comics.xlsx"))
	w.Header().Set("Content-Length", strconv.Itoa(file.Len()))
	_, _ = file.WriteTo(w)
}

// wholeNumber is a number that is written as itself, so 007 stays text.
var wholeNumber = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})$`)

// writeXLSX writes rows as a workbook of one sheet, the first row its head. Cells are
// text, which nothing runs or makes a date of, but whole numbers in column numbers.
func writeXLSX(w io.Writer, rows [][]string, widths []int, numbers int) error {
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
		sheet  = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
		pack   = "http://schemas.openxmlformats.org/package/2006/"
		kind   = "application/vnd.openxmlformats-officedocument.spreadsheetml."
	)
	for _, p := range [][2]string{
		{"[Content_Types].xml", `<Types xmlns="` + pack + `content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="` + kind + `sheet.main+xml"/>` +
			`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="` + kind + `worksheet+xml"/>` +
			`<Override PartName="/xl/styles.xml" ContentType="` + kind + `styles+xml"/>` +
			`<Override PartName="/xl/sharedStrings.xml" ContentType="` + kind + `sharedStrings+xml"/></Types>`},
		{"_rels/.rels", `<Relationships xmlns="` + pack + `relationships"><Relationship Id="rId1" Type="` + office + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<workbook xmlns="` + sheet + `" xmlns:r="` + office + `"><sheets><sheet name="Comics" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="` + pack + `relationships">` +
			`<Relationship Id="rId1" Type="` + office + `/worksheet" Target="worksheets/sheet1.xml"/>` +
			`<Relationship Id="rId2" Type="` + office + `/styles" Target="styles.xml"/>` +
			`<Relationship Id="rId3" Type="` + office + `/sharedStrings" Target="sharedStrings.xml"/></Relationships>`},
		{"xl/styles.xml", `<styleSheet xmlns="` + sheet + `">` +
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

	var b, texts strings.Builder
	at, cells := map[string]int{}, 0
	last := string(rune('A' + len(rows[0]) - 1))
	size := last + strconv.Itoa(len(rows))
	b.WriteString(`<worksheet xmlns="` + sheet + `"><dimension ref="A1:` + size + `"/><sheetViews><sheetView workbookViewId="0">` +
		`<pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews><cols>`)
	for i, w := range widths {
		n := strconv.Itoa(i + 1)
		b.WriteString(`<col min="` + n + `" max="` + n + `" width="` + strconv.Itoa(w) + `" customWidth="1"/>`)
	}
	b.WriteString(`</cols><sheetData>`)
	for y, row := range rows {
		line := strconv.Itoa(y + 1)
		b.WriteString(`<row r="` + line + `">`)
		for x, text := range row {
			if text == "" {
				continue
			}
			b.WriteString(`<c r="` + string(rune('A'+x)) + line + `"`)
			if y > 0 && x == numbers && wholeNumber.MatchString(text) {
				b.WriteString(`><v>` + text + `</v></c>`)
				continue
			}
			style := "2"
			if y == 0 {
				style = "1"
			}
			n, ok := at[text]
			if !ok {
				n = len(at)
				at[text] = n
				texts.WriteString(`<si><t xml:space="preserve">`)
				_ = xml.EscapeText(&texts, []byte(cellText(text))) // a strings.Builder never fails
				texts.WriteString(`</t></si>`)
			}
			cells++
			b.WriteString(` s="` + style + `" t="s"><v>` + strconv.Itoa(n) + `</v></c>`)
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</sheetData><autoFilter ref="A1:` + size + `"/></worksheet>`)
	if err := part("xl/worksheets/sheet1.xml", b.String()); err != nil {
		return err
	}
	if err := part("xl/sharedStrings.xml", `<sst xmlns="`+sheet+`" count="`+strconv.Itoa(cells)+`" uniqueCount="`+strconv.Itoa(len(at))+`">`+texts.String()+`</sst>`); err != nil {
		return err
	}
	return z.Close()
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

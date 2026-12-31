package metadata

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
)

var xmlDeclaration = regexp.MustCompile(`^\s*<\?xml\s[^>]*\?>\s*`)

// UpdateComicInfo puts the fields that set has into the ComicInfo.xml old, and
// returns the new file. It changes only those: page notes, fields LCS doesn't
// know and ones it can't make sense of stay character for character. old may be
// empty. It fails when old can't be read in full, because a new file would then
// lose what it says.
func UpdateComicInfo(old []byte, set *ComicInfo) ([]byte, error) {
	text, sure, err := toUTF8(old)
	if err != nil {
		return nil, err
	}
	if !sure {
		return nil, errors.New("its text encoding isn't clear")
	}
	text = xmlDeclaration.ReplaceAll(text, nil) // it can name the old encoding
	if len(bytes.TrimSpace(text)) == 0 {
		text = []byte("<ComicInfo>\n</ComicInfo>\n")
	}

	var out bytes.Buffer
	out.WriteString(xml.Header)
	fields := set.Fields()
	written := map[string]bool{}
	d := xml.NewDecoder(bytes.NewReader(text))
	depth, copied, child, root := 0, 0, 0, false
	var space, name string // of the root, and of the field being read
	for {
		start := int(d.InputOffset())
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		end := int(d.InputOffset())
		switch tok := tok.(type) {
		case xml.StartElement:
			depth++
			if depth == 1 {
				// A prefix ("x:ComicInfo") would need one on every field too.
				if root || !bytes.HasPrefix(text[start:], []byte("<ComicInfo")) || tok.Name.Local != "ComicInfo" {
					return nil, fmt.Errorf("it holds <%s>, not one <ComicInfo>", tok.Name.Local)
				}
				root, space = true, tok.Name.Space
				if bytes.HasSuffix(text[start:end], []byte("/>")) {
					out.Write(text[:end-2])
					out.WriteString(">")
					writeMissing(&out, fields, written)
					out.WriteString("</ComicInfo>")
					copied = end
				}
			}
			if depth == 2 {
				child, name = start, tok.Name.Local
				if tok.Name.Space != space {
					name = "" // someone else's
				}
			}
		case xml.EndElement:
			if depth == 2 && fields[name] != "" {
				out.Write(text[copied:child])
				writeField(&out, name, fields[name])
				written[name] = true
				copied = end
			}
			if depth == 1 && copied < end {
				out.Write(bytes.TrimRight(text[copied:start], " \t\r\n"))
				writeMissing(&out, fields, written)
				copied = start
			}
			depth--
		}
	}
	if !root {
		return nil, errors.New("it holds no <ComicInfo>")
	}
	out.Write(text[copied:])
	return out.Bytes(), nil
}

// FieldOrder is the fields UpdateComicInfo can set, as they are written.
var FieldOrder = []string{"Title", "Series", "Number", "Volume", "Summary", "Year", "Month", "Day", "Writer", "Penciller",
	"Inker", "Colorist", "Letterer", "CoverArtist", "Editor", "Publisher", "Genre", "PageCount", "Format"}

// Fields is what each of FieldOrder says, "" for nothing.
func (ci *ComicInfo) Fields() map[string]string {
	num := func(n int) string {
		if n <= 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	return map[string]string{
		"Title": ci.Title, "Series": ci.Series, "Number": ci.Number, "Volume": ci.Volume, "Summary": ci.Summary,
		"Year": num(ci.Year), "Month": num(ci.Month), "Day": num(ci.Day),
		"Writer": ci.Writer, "Penciller": ci.Penciller, "Inker": ci.Inker, "Colorist": ci.Colorist,
		"Letterer": ci.Letterer, "CoverArtist": ci.CoverArtist, "Editor": ci.Editor,
		"Publisher": ci.Publisher, "Genre": ci.Genre, "PageCount": num(ci.PageCount), "Format": ci.Format,
	}
}

func writeField(out *bytes.Buffer, name, value string) {
	out.WriteString("<" + name + ">")
	xml.EscapeText(out, []byte(value))
	out.WriteString("</" + name + ">")
}

// writeMissing adds the fields the file didn't have, each on a line of its own.
func writeMissing(out *bytes.Buffer, fields map[string]string, written map[string]bool) {
	for _, name := range FieldOrder {
		if fields[name] != "" && !written[name] {
			out.WriteString("\n  ")
			writeField(out, name, fields[name])
		}
	}
	out.WriteString("\n")
}

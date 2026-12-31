package metadata

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/encoding/unicode"
)

var xmlEncoding = regexp.MustCompile(`^\s*<\?xml[^>]*?\sencoding\s*=\s*["']([^"']+)["']`)

// toUTF8 turns an XML file into UTF-8 without a byte order mark. sure is false
// when some of it had to be guessed: good enough to show, not to write back.
func toUTF8(data []byte) (text []byte, sure bool, err error) {
	var enc encoding.Encoding
	switch {
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}), bytes.HasPrefix(data, []byte{'<', 0}):
		enc = unicode.UTF16(unicode.LittleEndian, unicode.UseBOM)
		if data[0] == '<' {
			enc = unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM)
		}
	case bytes.HasPrefix(data, []byte{0xFE, 0xFF}), bytes.HasPrefix(data, []byte{0, '<'}):
		enc = unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM)
	default:
		data = bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF"))
		name := "utf-8"
		if m := xmlEncoding.FindSubmatch(data); m != nil {
			name = strings.ToLower(string(m[1]))
		}
		// Saved again by an editor that left the first line as it was.
		if strings.HasPrefix(name, "utf") || strings.HasPrefix(name, "ucs") {
			text, sure = fixUTF8(data)
			return text, sure, nil
		}
		enc, err = htmlindex.Get(name) // Latin 1 is read as Windows-1252, its superset
		if err != nil {
			if utf8.Valid(data) {
				return data, false, nil
			}
			return nil, false, fmt.Errorf("unknown text encoding %q", name)
		}
		// Accents that are right in UTF-8 are never right in this one too.
		if enc == charmap.Windows1252 && utf8.Valid(data) {
			return data, true, nil
		}
	}
	text, err = enc.NewDecoder().Bytes(data)
	if err != nil {
		return nil, false, err
	}
	text = bytes.TrimPrefix(text, []byte("\uFEFF"))
	return text, !bytes.ContainsRune(text, utf8.RuneError), nil
}

// fixUTF8 reads the bytes that aren't UTF-8 as Windows-1252, what a file that
// wrongly says UTF-8, or says nothing, most often is.
func fixUTF8(data []byte) (text []byte, valid bool) {
	if utf8.Valid(data) {
		return data, true
	}
	var out bytes.Buffer
	for len(data) > 0 {
		r, n := utf8.DecodeRune(data)
		if r == utf8.RuneError && n == 1 {
			r = charmap.Windows1252.DecodeByte(data[0])
		}
		out.WriteRune(r)
		data = data[n:]
	}
	return out.Bytes(), false
}

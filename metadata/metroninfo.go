package metadata

import (
	"bytes"
	"encoding/xml"
	"slices"
	"strconv"
	"strings"
)

// MetronInfo.xml is what Metron's own tagging apps write, some beside a
// ComicInfo.xml and some in its place. See
// https://metron-project.github.io/docs/category/metroninfo

type metronInfo struct {
	IDs []struct {
		Source  string `xml:"source,attr"`
		Primary string `xml:"primary,attr"`
		ID      string `xml:",chardata"`
	} `xml:"IDS>ID"`
	Publisher string `xml:"Publisher>Name"`
	Series    struct {
		ID     string `xml:"id,attr"`
		Name   string
		Volume string
		Format string
	}
	MangaVolume     string
	CollectionTitle string
	Number          string
	Stories         []string `xml:"Stories>Story"`
	Summary         string
	CoverDate       string
	StoreDate       string
	PageCount       string
	Notes           string
	Genres          []string `xml:"Genres>Genre"`
	Characters      []string `xml:"Characters>Character"`
	Teams           []string `xml:"Teams>Team"`
	Arcs            []struct {
		Name   string
		Number string
	} `xml:"Arcs>Arc"`
	URLs    []string `xml:"URLs>URL"`
	Credits []struct {
		Creator string
		Roles   []string `xml:"Roles>Role"`
	} `xml:"Credits>Credit"`
}

// isMetronInfo reports whether an XML file is a MetronInfo.xml, by its first element.
func isMetronInfo(text []byte) bool {
	d := xml.NewDecoder(bytes.NewReader(text))
	d.CharsetReader = alreadyUTF8
	d.Strict = false
	for {
		tok, err := d.Token()
		if err != nil {
			return false
		}
		if t, ok := tok.(xml.StartElement); ok {
			return strings.EqualFold(t.Name.Local, "MetronInfo")
		}
	}
}

// metronFormats are Metron's names for ComicInfo.xml's.
var metronFormats = map[string]string{
	"trade paperback": "TPB",
	"single issue":    "",
	"limited series":  "",
	"one-shot":        "One-Shot",
	"digital chapter": "",
}

// metronRoles says which of ComicInfo.xml's credits a role is.
var metronRoles = map[string]func(*ComicInfo) *string{
	"writer": func(c *ComicInfo) *string { return &c.Writer }, "script": func(c *ComicInfo) *string { return &c.Writer },
	"story": func(c *ComicInfo) *string { return &c.Writer }, "plot": func(c *ComicInfo) *string { return &c.Writer },
	"artist": func(c *ComicInfo) *string { return &c.Penciller }, "penciller": func(c *ComicInfo) *string { return &c.Penciller },
	"illustrator": func(c *ComicInfo) *string { return &c.Penciller }, "breakdowns": func(c *ComicInfo) *string { return &c.Penciller },
	"layouts": func(c *ComicInfo) *string { return &c.Penciller },
	"inker":   func(c *ComicInfo) *string { return &c.Inker }, "embellisher": func(c *ComicInfo) *string { return &c.Inker },
	"finishes": func(c *ComicInfo) *string { return &c.Inker }, "ink assists": func(c *ComicInfo) *string { return &c.Inker },
	"colorist":               func(c *ComicInfo) *string { return &c.Colorist },
	"digital art technician": func(c *ComicInfo) *string { return &c.Colorist },
	"letterer":               func(c *ComicInfo) *string { return &c.Letterer },
	"cover":                  func(c *ComicInfo) *string { return &c.CoverArtist },
	"editor":                 func(c *ComicInfo) *string { return &c.Editor },
}

func parseMetronInfo(text []byte) (*ComicInfo, error) {
	var doc metronInfo
	d := xml.NewDecoder(bytes.NewReader(text))
	d.CharsetReader = alreadyUTF8
	d.Strict = false
	d.Entity = xml.HTMLEntity
	if err := d.Decode(&doc); err != nil {
		return nil, err
	}
	clean := func(list []string) (out []string) {
		for _, s := range list {
			// A comma would make two of one.
			s = strings.Join(strings.Fields(strings.ReplaceAll(s, ",", " ")), " ")
			if s != "" && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		return out
	}
	format := strings.TrimSpace(doc.Series.Format)
	if f, ok := metronFormats[strings.ToLower(format)]; ok {
		format = f
	}
	info := &ComicInfo{
		Title: strings.TrimSpace(doc.CollectionTitle), Series: strings.TrimSpace(doc.Series.Name),
		Number: strings.TrimSpace(doc.Number), Format: format,
		Volume:  strings.TrimSpace(doc.Series.Volume),
		Summary: strings.TrimSpace(doc.Summary), Publisher: strings.TrimSpace(doc.Publisher),
		Characters: strings.Join(clean(doc.Characters), ", "), Teams: strings.Join(clean(doc.Teams), ", "),
		Genre: strings.Join(clean(doc.Genres), ", "), PageCount: number(doc.PageCount),
	}
	if info.Volume == "" {
		info.Volume = strings.TrimSpace(doc.MangaVolume)
	}
	if info.Title == "" {
		var stories []string
		for _, s := range doc.Stories {
			if s = strings.TrimSpace(s); s != "" {
				stories = append(stories, s)
			}
		}
		info.Title = strings.Join(stories, "; ")
	}
	for _, date := range []string{doc.CoverDate, doc.StoreDate} {
		// "2024-06-05", with a time zone behind it if need be.
		p := strings.SplitN(strings.TrimSpace(date), "-", 3)
		if info.Year = number(p[0]); info.Year == 0 {
			continue
		}
		if len(p) > 1 {
			info.Month = number(p[1])
		}
		if len(p) > 2 && len(p[2]) >= 2 {
			info.Day = number(p[2][:2])
		}
		break
	}
	names := map[*string][]string{}
	for _, c := range doc.Credits {
		for _, role := range c.Roles {
			if field := metronRoles[strings.ToLower(strings.TrimSpace(role))]; field != nil {
				names[field(info)] = append(names[field(info)], c.Creator)
			}
		}
	}
	for field, list := range names {
		*field = strings.Join(clean(list), ", ")
	}
	for _, a := range doc.Arcs {
		if name := strings.TrimSpace(a.Name); name != "" {
			info.Arcs = append(info.Arcs, Arc{Name: name, Number: strings.TrimSpace(a.Number)})
		}
	}
	info.VineIssue, info.VineVolume = vineNumbers(doc.Notes, strings.Join(doc.URLs, "\n"))
	for _, id := range doc.IDs {
		if strings.EqualFold(strings.ReplaceAll(id.Source, " ", ""), "ComicVine") {
			if n := number(id.ID); n > 0 {
				info.VineIssue = n
			}
			// The series' number is of the place that is named as the main one.
			if n := number(doc.Series.ID); n > 0 && (id.Primary == "true" || id.Primary == "1") {
				info.VineVolume = n
			}
		}
	}
	return info, nil
}

// MetronAsComicInfo writes what a MetronInfo.xml says as a ComicInfo.xml, for a
// comic that is to get one: apps that read both take that one, and without the
// rest in it details would seem lost.
func MetronAsComicInfo(data []byte) ([]byte, error) {
	info, err := ParseComicInfo(data)
	if err != nil {
		return nil, err
	}
	var doc struct {
		XMLName xml.Name `xml:"ComicInfo"`
		*ComicInfo
		StoryArc       string `xml:",omitempty"`
		StoryArcNumber string `xml:",omitempty"`
		Year           int    `xml:",omitempty"`
		Month          int    `xml:",omitempty"`
		Day            int    `xml:",omitempty"`
		Web            string `xml:",omitempty"`
		Notes          string `xml:",omitempty"`
	}
	doc.ComicInfo, doc.Year, doc.Month, doc.Day = info, info.Year, info.Month, info.Day
	var arcs, numbers []string
	for _, a := range info.Arcs {
		arcs = append(arcs, strings.Join(strings.Fields(strings.ReplaceAll(a.Name, ",", " ")), " "))
		numbers = append(numbers, a.Number)
	}
	doc.StoryArc = strings.Join(arcs, ", ")
	if !slices.Contains(numbers, "") { // the two lists go by place
		doc.StoryArcNumber = strings.Join(numbers, ", ")
	}
	if info.VineIssue > 0 {
		doc.Notes = "[CVDB" + strconv.Itoa(info.VineIssue) + "]"
	}
	if info.VineVolume > 0 {
		doc.Web = "https://comicvine.gamespot.com/volume/4050-" + strconv.Itoa(info.VineVolume) + "/"
	}
	out, err := xml.MarshalIndent(doc, "", "  ")
	return append([]byte(xml.Header), out...), err
}

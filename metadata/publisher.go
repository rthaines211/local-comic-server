package metadata

import (
	"strings"

	"golang.org/x/text/unicode/norm"
)

// publisherAliases maps a lowercased, trimmed publisher string to its
// canonical display name. ComicInfo.xml publisher tags are free text, so the
// same imprint arrives under several spellings ("DC" vs "DC Comics") and
// casings ("BOOM! Studios" vs "Boom! Studios"). Left unnormalized these split
// into separate library sections, facet chips and stats entries.
//
// Only the variants actually observed in a library need an entry; anything
// unlisted passes through trimmed but otherwise untouched.
var publisherAliases = map[string]string{
	"dc":                         "DC Comics",
	"dc comics":                  "DC Comics",
	"marvel":                     "Marvel",
	"marvel comics":              "Marvel",
	"marvel entertainment":       "Marvel",
	"marvel entertainment, inc":  "Marvel",
	"marvel entertainment, inc.": "Marvel",
	"image":                      "Image Comics",
	"image comics":               "Image Comics",
	"vault":                      "Vault Comics",
	"vault comics":               "Vault Comics",
	"boom! studios":              "BOOM! Studios",
	"boom studios":               "BOOM! Studios",
	"idw":                        "IDW Publishing",
	"idw publishing":             "IDW Publishing",
	"dark horse":                 "Dark Horse Comics",
	"dark horse comics":          "Dark Horse Comics",
	"dynamite":                   "Dynamite Entertainment",
	"dynamite entertainment":     "Dynamite Entertainment",
}

// CanonicalPublisher normalizes a raw publisher string to a single canonical
// spelling. Unknown publishers are returned trimmed, preserving their original
// casing — this collapses known variants without mangling imprints we have no
// opinion about.
func CanonicalPublisher(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if canon, ok := publisherAliases[strings.ToLower(trimmed)]; ok {
		return canon
	}
	return trimmed
}

// folderPublishers are more names of publishers that a folder of series can
// have, for PublisherFolder. The publisher is spelled as ComicVine does, which
// is what most tagged comics have.
var folderPublishers = map[string]string{
	"2000 ad": "Rebellion", "rebellion": "Rebellion",
	"ablaze": "Ablaze", "ablaze publishing": "Ablaze",
	"aftershock": "AfterShock Comics", "aftershock comics": "AfterShock Comics",
	"ahoy comics": "Ahoy Comics", "antarctic press": "Antarctic Press",
	"archie": "Archie Comics", "archie comics": "Archie Comics",
	"avatar press": "Avatar Press", "awa studios": "AWA Studios",
	"black mask studios": "Black Mask Studios", "boom": "BOOM! Studios", "boom!": "BOOM! Studios",
	"casterman": "Casterman", "charlton": "Charlton", "charlton comics": "Charlton",
	"dargaud": "Dargaud", "delcourt": "Delcourt", "dell comics": "Dell",
	"drawn & quarterly": "Drawn & Quarterly", "drawn and quarterly": "Drawn & Quarterly",
	"dstlry": "DSTLRY", "dupuis": "Dupuis", "dynamite comics": "Dynamite Entertainment",
	"ec comics": "EC", "eclipse comics": "Eclipse Comics", "fantagraphics": "Fantagraphics",
	"fantagraphics books": "Fantagraphics", "first comics": "First Comics",
	"glenat": "Glénat", "glénat": "Glénat", "gold key": "Gold Key", "gold key comics": "Gold Key",
	"harvey comics": "Harvey", "humanoids": "Humanoids", "idw comics": "IDW Publishing",
	"kodansha": "Kodansha", "kodansha comics": "Kodansha Comics USA",
	"mad cave": "Mad Cave Studios", "mad cave studios": "Mad Cave Studios",
	"oni press": "Oni Press", "scout comics": "Scout Comics",
	"seven seas": "Seven Seas Entertainment", "seven seas entertainment": "Seven Seas Entertainment",
	"shueisha": "Shueisha", "titan comics": "Titan Comics", "tokyopop": "Tokyopop",
	"top cow": "Top Cow", "valiant": "Valiant", "valiant comics": "Valiant", "vertigo": "Vertigo",
	"viz": "Viz", "viz media": "Viz", "wildstorm": "WildStorm", "yen press": "Yen Press",
	"zenescope": "Zenescope", "zenescope entertainment": "Zenescope",
}

// PublisherFolder is the publisher that a folder is named after, "" when it is
// no publisher this knows: "Marvel" is one, "Batman" isn't.
func PublisherFolder(name string) string {
	key := strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(norm.NFC.String(name), "_", " ")), " "))
	if key == "vault" { // more likely where someone keeps things
		return ""
	}
	if p, ok := publisherAliases[key]; ok {
		return p
	}
	return folderPublishers[key]
}

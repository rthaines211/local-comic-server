package metadata

import "testing"

func TestCanonicalPublisher(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		// The variants actually observed splitting the live library.
		{"dc short form", "DC", "DC Comics"},
		{"dc canonical", "DC Comics", "DC Comics"},
		{"marvel legal name", "Marvel Entertainment, Inc.", "Marvel"},
		{"marvel canonical", "Marvel", "Marvel"},
		{"image short form", "Image", "Image Comics"},
		{"vault short form", "Vault", "Vault Comics"},
		{"boom casing", "Boom! Studios", "BOOM! Studios"},
		{"boom canonical", "BOOM! Studios", "BOOM! Studios"},

		// Whitespace and casing.
		{"leading/trailing space", "  DC Comics  ", "DC Comics"},
		{"lowercase input", "dc comics", "DC Comics"},
		{"uppercase input", "MARVEL", "Marvel"},

		// Pass-through: unknown publishers keep their original casing.
		{"unknown preserved", "Harry N. Abrams", "Harry N. Abrams"},
		{"unknown trimmed", "  Splitter  ", "Splitter"},

		// Empty stays empty so callers can distinguish "no publisher".
		{"empty", "", ""},
		{"whitespace only", "   ", ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := CanonicalPublisher(tc.in); got != tc.want {
				t.Errorf("CanonicalPublisher(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// Every alias must map to a value that is itself stable, or grouping still
// splits: canon(canon(x)) must equal canon(x).
func TestCanonicalPublisherIsIdempotent(t *testing.T) {
	for variant := range publisherAliases {
		once := CanonicalPublisher(variant)
		twice := CanonicalPublisher(once)
		if once != twice {
			t.Errorf("not idempotent for %q: %q -> %q", variant, once, twice)
		}
	}
}

// Task 129.
func TestPublishersHaveOneSpelling(t *testing.T) {
	if n := len(publisherSpellings); n < 28 { // the eight of before, and twenty more
		t.Errorf("only %d publishers", n)
	}
	seen := map[string]string{}
	for canon, others := range publisherSpellings {
		for _, name := range append(others, canon) {
			if got := CanonicalPublisher(name); got != canon {
				t.Errorf("%q is %q, want %q", name, got, canon)
			}
			if was := seen[publisherKey(name)]; was != "" && was != canon {
				t.Errorf("%q is of %q and %q", name, was, canon)
			}
			seen[publisherKey(name)] = canon
		}
	}
	for in, want := range map[string]string{
		"VIZ Media LLC": "Viz", "VIZ Media": "Viz", "Oni Press, Inc.": "Oni Press", "TITAN": "Titan Comics",
		"Kodansha": "Kodansha", "Titan Books": "Titan Books", "Vertigo": "Vertigo", "Acme, Inc.": "Acme, Inc.",
	} {
		if got := CanonicalPublisher(in); got != want {
			t.Errorf("%q is %q, want %q", in, got, want)
		}
	}
	// A folder and a tag give one publisher.
	for folder, canon := range folderPublishers {
		if got := CanonicalPublisher(canon); got != canon {
			t.Errorf("folder %q gives %q, a tag %q", folder, canon, got)
		}
	}
	// A folder called after a word in a title isn't a publisher's.
	for _, name := range []string{"Titan", "Eclipse", "Scout", "Oni", "Avatar"} {
		if got := PublisherFolder(name); got != "" {
			t.Errorf("the folder %q is %q", name, got)
		}
	}
}

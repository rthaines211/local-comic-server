package metadata

import "testing"

func TestLanguageOf(t *testing.T) {
	for publisher, want := range map[string]string{
		"Panini Verlag": "de", "Panini Deutschland": "de", "Cross Cult": "de", "Egmont Ehapa Verlag": "de",
		"Splitter": "de", "Carlsen Verlag": "de",
		"Panini España": "es", "Glénat España": "es", "ECC Ediciones": "es", "Editorial Televisa": "es",
		"Panini France": "fr", "Glénat": "fr", "Urban Comics": "fr", "Éditions Dupuis": "fr", "Dargaud": "fr",
		"Edizioni Star Comics": "it", "RW Edizioni": "it", "SaldaPress": "it",
		"Panini Brasil": "pt", "Editora Abril": "pt", "Abril": "pt", "Egmont Polska": "pl", "TM-Semic": "pl",
		"Atlantic Förlag": "sv",
		"Panini Comics":   "", "Image": "", "DC Comics": "", "Marvel": "", "Dark Horse Comics": "", "": "",
		"Soleil": "fr", "Solar Comics": "", "Kanata Press": "", "Eccentric Comics": "", "Splitterhouse": "",
	} {
		if got := LanguageOf(publisher); got != want {
			t.Errorf("LanguageOf(%q) = %q, want %q", publisher, got, want)
		}
	}
}

func TestNameLanguage(t *testing.T) {
	for name, want := range map[string]string{
		"Saga (2012) (French)": "fr", "Saga [GER]": "de", "Saga T01.cbz": "fr", "Saga (Panini España)": "es",
		"Saga (English)": "en", "Saga (pt-BR)": "pt", "Saga (2012)": "", "The French Dispatch": "", "Saga (Panini Comics)": "",
	} {
		if got := NameLanguage(name); got != want {
			t.Errorf("NameLanguage(%q) = %q, want %q", name, got, want)
		}
	}
}

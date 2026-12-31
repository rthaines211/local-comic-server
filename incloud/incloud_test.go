package incloud

import "testing"

func TestName(t *testing.T) {
	for path, want := range map[string]string{
		"/Users/me/Library/Mobile Documents/com~apple~CloudDocs/Comics":  "iCloud",
		"/Users/me/Documents/Comics":                                     "iCloud",
		"/Users/me/Library/CloudStorage/Dropbox/Comics":                  "Dropbox",
		"/Users/me/Library/CloudStorage/OneDrive-Personal/Comics":        "OneDrive",
		"/Users/me/Library/CloudStorage/GoogleDrive-me@example.com/Mine": "Google Drive",
		"/Users/me/Library/CloudStorage/Other-me@example.com":            "the cloud",
	} {
		if got := Name(path); got != want {
			t.Errorf("%s is in %q, want %q", path, got, want)
		}
	}
}

func TestPlaceholder(t *testing.T) {
	for name, want := range map[string]string{".Saga 001.cbz.icloud": "Saga 001.cbz", "Saga.icloud": "", ".DS_Store": "", ".icloud": ""} {
		if got, ok := Placeholder(name); ok != (want != "") || ok && got != want {
			t.Errorf("%s: %q, %v", name, got, ok)
		}
	}
}

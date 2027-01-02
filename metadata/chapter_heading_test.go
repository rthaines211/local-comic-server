package metadata

import "testing"

func TestChapterHeadings(t *testing.T) {
	for text, want := range map[string]bool{
		"CHAPTER TWO\nThe Long Night":        true,
		"Iron Garden\nChapter 3":             true,
		"PART IV":                            true,
		"ISSUE 12\nWritten by A. Writer":     true,
		"CHAPTER ONE 5\nCHAPTER TWO 29":      false, // contents
		"We are part of it. Issue an order!": false,
		"A chapter a day":                    false,
		"Chapter 2 is where I stopped, and then the rain came, so I put the book away and went home to sleep for a week at last": false,
	} {
		if got := len(DetectTextDividers(map[int]string{4: text}, nil)) == 1; got != want {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
}

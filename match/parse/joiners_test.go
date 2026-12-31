package parse

import "testing"

func TestJoined(t *testing.T) {
	for in, want := range map[string]string{
		"Batman & Robin": "Batman and Robin", "Batman + Robin": "Batman and Robin", "Batman and Robin": "Batman and Robin",
		"Batman&Robin": "Batman and Robin", "A+X": "A and X", "A+B+C": "A and B and C",
		"Crossed +100": "Crossed +100", "Crossed + 100": "Crossed + 100", "Saga+": "Saga+", "Saga": "Saga",
	} {
		if got := Joined(in); got != want {
			t.Errorf("Joined(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"Batman & Robin": "Batman and Robin", "Batman and Robin": "Batman & Robin", "Sandman": "", "Crossed +100": "", "Andy": "",
	} {
		if got := OtherJoiner(in); got != want {
			t.Errorf("OtherJoiner(%q) = %q, want %q", in, got, want)
		}
	}
	if JoinedKey("Batman & Robin") != JoinedKey("Batman and Robin") || JoinedKey("Batman + Robin") != JoinedKey("Batman and Robin") {
		t.Error("keys differ")
	}
}

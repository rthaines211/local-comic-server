package comicvine

import "testing"

func TestStripHTMLLeavesOutTheTableOfCovers(t *testing.T) {
	const table = `<h4>List of covers and their creators:</h4><table data-max-width="true"><thead><tr><th scope="col">Cover</th><th>Name</th><th>Creator(s)</th></tr></thead><tbody><tr><td>Reg</td><td>Regular Cover</td><td>Fiona Staples</td></tr></tbody></table>`
	for in, want := range map[string]string{
		"<p>Two soldiers &amp; a baby.</p>" + table:              "Two soldiers & a baby.",
		"<p>Story.</p>" + table + "<p>Continued in issue 2.</p>": "Story.\n\nContinued in issue 2.",
		"<p>Story.</p><table><tr><td>Reg</td>":                   "Story.",
		table:                                                    "",
		"Story. List of covers and their creators: Cover Name Creator(s) Reg Regular Cover Fiona Staples": "Story.",
		"<p>They sit at the table. A stable life.</p>":                                                    "They sit at the table. A stable life.",
	} {
		if got := StripHTML(in); got != want {
			t.Errorf("%.40s: %q, want %q", in, got, want)
		}
	}
}

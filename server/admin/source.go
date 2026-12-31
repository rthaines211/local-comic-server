package admin

import (
	_ "embed"
	"regexp"
	"runtime/debug"
	"strings"
)

const repoURL = "https://github.com/rthaines211/local-comic-server"

// Commit is the commit this server was built from, when the build says so
// (-ldflags "-X …/server/admin.Commit=…", as the Dockerfile does).
var Commit string

// archived holds the commit when the source came from git archive or from one of
// GitHub's downloads: .gitattributes has git write it there. LCS for the Mac is
// built that way.
//
//go:embed commit.txt
var archived string

var commitHash = regexp.MustCompile(`^[0-9a-f]{40}$`)

// SourceURL is where the code of this server is. exact says that it is the very
// code it was built from; else that isn't known, or it was changed since.
func SourceURL() (url string, exact bool) {
	info, _ := debug.ReadBuildInfo()
	if c := builtFrom(Commit, archived, info); c != "" {
		return repoURL + "/tree/" + c, true
	}
	return repoURL, false
}

func builtFrom(commit, archived string, info *debug.BuildInfo) string {
	for _, c := range []string{commit, archived} {
		if c = strings.TrimSpace(c); commitHash.MatchString(c) {
			return c
		}
	}
	if info == nil {
		return ""
	}
	revision, changed := "", false
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			changed = s.Value == "true"
		}
	}
	if changed || !commitHash.MatchString(revision) {
		return ""
	}
	return revision
}

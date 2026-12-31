package admin

import (
	"runtime/debug"
	"strings"
	"testing"
)

func TestBuiltFrom(t *testing.T) {
	a, b, c := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	vcs := func(changed string) *debug.BuildInfo {
		return &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: c}, {Key: "vcs.modified", Value: changed}}}
	}
	for _, tc := range []struct {
		commit, archived string
		info             *debug.BuildInfo
		want             string
	}{
		{a, b + "\n", vcs("false"), a},
		{"", b + "\n", vcs("false"), b},
		{"", "$Format:%H$\n", vcs("false"), c},
		{"", "$Format:%H$\n", vcs("true"), ""}, // not the code of that commit
		{"dev", "$Format:%H$\n", nil, ""},
		{"../../evil", "", nil, ""},
	} {
		if got := builtFrom(tc.commit, tc.archived, tc.info); got != tc.want {
			t.Errorf("%q %q: %q, want %q", tc.commit, tc.archived, got, tc.want)
		}
	}
}

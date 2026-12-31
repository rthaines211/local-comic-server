package store

import (
	"encoding/json"
	"strings"
)

// A credit's Role can hold several jobs ("writer, artist"), so one job is
// changed without touching the person's others. What someone typed is noted in
// manual_fields by job, "writer" or "penciller"; "creators" there is both, from
// before they were told apart.

// WriterJob and PencillerJob tell the two jobs that can be typed.
func WriterJob(job string) bool { return strings.Contains(strings.ToLower(job), "writer") }

func PencillerJob(job string) bool {
	job = strings.ToLower(job)
	return strings.Contains(job, "pencil") || strings.Contains(job, "artist") && !strings.Contains(job, "cover")
}

// HasJob is whether one of the jobs in a role is the one asked for.
func HasJob(role string, is func(job string) bool) bool {
	for _, job := range strings.Split(role, ",") {
		if is(job) {
			return true
		}
	}
	return false
}

// keepJobs leaves out the jobs that keep says no to, and whoever has none left.
func keepJobs(list []Creator, keep func(job string) bool) []Creator {
	out := []Creator{}
	for _, c := range list {
		var jobs []string
		for _, job := range strings.Split(c.Role, ",") {
			if job = strings.TrimSpace(job); keep(job) {
				jobs = append(jobs, job)
			}
		}
		if len(jobs) > 0 {
			c.Role = strings.Join(jobs, ", ")
			out = append(out, c)
		}
	}
	return out
}

// typeCredit puts the names someone typed in the place of whoever had the job.
// A name that is known already keeps its ComicVine number.
func typeCredit(list []Creator, names, job string, is func(string) bool) []Creator {
	out := keepJobs(list, func(j string) bool { return !is(j) })
	for _, name := range strings.Split(names, ",") {
		if name = strings.TrimSpace(name); name != "" {
			out = append(out, Creator{ID: creatorID(list, name), Name: name, Role: job})
		}
	}
	return out
}

func creatorID(list []Creator, name string) int64 {
	for _, c := range list {
		if c.ID != 0 && strings.EqualFold(c.Name, name) {
			return c.ID
		}
	}
	return 0
}

// typedJobs is which jobs of a series someone typed.
func typedJobs(typed func(col string) bool) func(job string) bool {
	writer, penciller := typed("creators") || typed("writer"), typed("creators") || typed("penciller")
	return func(job string) bool { return writer && WriterJob(job) || penciller && PencillerJob(job) }
}

// mergeCredits is what a match says, with the jobs someone typed as they are in
// stored. Both are JSON. With old notes (typed "creators") nothing is taken from
// the match: they don't say what else was typed.
func mergeCredits(stored, match string, typed func(col string) bool) (string, error) {
	if typed("creators") {
		return stored, nil
	}
	if !typed("writer") && !typed("penciller") {
		return match, nil
	}
	var have, say []Creator
	_ = json.Unmarshal([]byte(stored), &have)
	_ = json.Unmarshal([]byte(match), &say)
	mine := typedJobs(typed)
	out := keepJobs(say, func(j string) bool { return !mine(j) })
	for _, c := range keepJobs(have, mine) {
		if c.ID == 0 {
			c.ID = creatorID(say, c.Name)
		}
		out = append(out, c)
	}
	b, err := json.Marshal(out)
	return string(b), err
}

package match

import (
	"encoding/json"
	"errors"
	"log"
	"strconv"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/match/localcv"
	"github.com/rthaines211/gutter-server/store"
)

// A matching data file ends on the day it was made. Comics that came out after that
// are tied to ComicVine's own issues (liveBind), and get their details from there.

// newerIssues gives the details of an issue of a volume that the file doesn't have, by
// ComicVine's number of it. ComicVine is asked once, and only if there is such an issue;
// mostly the list is on disk from when the comics were tied.
func (r *Runner) newerIssues(volumeID int) func(id int) (store.IssueEnrichment, bool) {
	var list map[int]comicvine.Issue
	return func(id int) (store.IssueEnrichment, bool) {
		if r.live == nil || volumeID == 0 {
			return store.IssueEnrichment{}, false
		}
		if list == nil {
			list = map[int]comicvine.Issue{}
			issues, err := r.live.ListVolumeIssues(volumeID)
			if err != nil {
				log.Printf("match: details of new issues of volume %d: %v", volumeID, err)
			}
			for _, i := range issues {
				list[i.ID] = i
			}
		}
		i, ok := list[id]
		if !ok {
			return store.IssueEnrichment{}, false
		}
		people := "[]"
		if v, err := r.st.GetVineIssue(int64(id)); err == nil {
			people = creatorsJSON(v.Creators)
		}
		return store.IssueEnrichment{VineID: id, Title: i.Title, Summary: i.Summary, CoverDate: i.CoverDate,
			Creators: people, EnrichedAt: r.nowMs()}, true
	}
}

// newerSeries is what a series gets its own details from when the file has none of its
// issues: the file's volume, or else ComicVine's. nil when neither can say.
func (r *Runner) newerSeries(volumeID int64) (*localcv.Issue, error) {
	v, err := r.cv.VolumeByID(volumeID)
	if err == nil {
		return &localcv.Issue{VolumeID: volumeID, VolumeName: v.Name, VolumeStartYear: v.StartYear, Publisher: v.Publisher, Description: v.Description}, nil
	}
	if !errors.Is(err, localcv.ErrNotFound) {
		return nil, unreadable(err)
	}
	d, err := r.live.GetVolume(int(volumeID))
	if err != nil {
		log.Printf("match: volume %d: %v", volumeID, err)
		return nil, nil // its issues have theirs
	}
	people, err := json.Marshal(d.Creators)
	if err != nil {
		return nil, err
	}
	return &localcv.Issue{VolumeID: volumeID, VolumeName: d.Name, VolumeStartYear: strconv.Itoa(d.StartYear), Publisher: d.Publisher,
		Description: d.Description, PersonCredits: string(people)}, nil
}

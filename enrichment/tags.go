package enrichment

import (
	"errors"
	"slices"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/store"
)

// Tagging apps leave ComicVine's own number of an issue in the comic. That says
// what the series is, whatever its folder is called.

// tagged is what the comics' numbers say: the volumes they are in, and whether
// that is sure enough to match without asking.
type tagged struct {
	volumes []int
	sure    bool
}

// tagTries is how many comics are looked up to find one whose number ComicVine
// still knows: it drops and merges issues.
const tagTries = 3

// lookAtTags asks ComicVine which volume the comics' numbers belong to. It's sure
// when all numbers are in one volume and at least half of the comics have one.
// Annuals and the like don't count: they are in a volume of their own.
func (w *Worker) lookAtTags(series *store.Series) (tagged, error) {
	tags, err := w.Store.ListVineTags(series.ID)
	if err != nil || len(tags) == 0 {
		return tagged{}, err
	}
	issues, err := w.Store.ListIssues(series.ID)
	if err != nil {
		return tagged{}, err
	}
	k := kindsOf(series, issues)
	var have []store.VineTag
	own := 0
	for _, i := range issues {
		if !k.own(i.ID) {
			continue
		}
		own++
		if tag, ok := tags[i.ID]; ok {
			have = append(have, tag)
		}
	}
	volume, err := w.volumeOf(have)
	if err != nil || volume == 0 {
		return tagged{}, err
	}
	others, err := w.outside(volume, have)
	if err != nil {
		return tagged{}, err
	}
	t := tagged{volumes: []int{volume}}
	if len(others) == 0 && 2*len(have) >= own {
		t.sure, err = w.usable(series, volume)
		return t, err
	}
	if len(others) > 0 {
		second, err := w.volumeOf(others)
		if err != nil {
			return tagged{}, err
		}
		if second != 0 && second != volume {
			t.volumes = append(t.volumes, second)
		}
	}
	return t, nil
}

// volumeOf is the volume of the first of some comics that ComicVine knows, 0 for
// none.
func (w *Worker) volumeOf(tags []store.VineTag) (int, error) {
	for _, tag := range tags[:min(len(tags), tagTries)] {
		if tag.Volume != 0 {
			return tag.Volume, nil
		}
		v, err := w.Client.IssueVolume(tag.Issue)
		if comicvine.Outage(err) {
			return 0, w.note(err)
		}
		if err == nil && v != 0 {
			return v, nil
		}
	}
	return 0, nil
}

// outside is which of the comics aren't in a volume. A list saved before one of
// them came out is asked for again.
func (w *Worker) outside(volume int, tags []store.VineTag) ([]store.VineTag, error) {
	for _, list := range []func(int) ([]comicvine.Issue, error){w.Client.ListVolumeIssues, w.Client.RefreshVolumeIssues} {
		if err := w.room(comicvine.Lists); err != nil {
			return nil, err
		}
		vines, err := list(volume)
		if comicvine.Outage(err) {
			return nil, w.note(err)
		}
		if err != nil {
			break // ComicVine dropped the volume
		}
		in := map[int]bool{}
		for _, v := range vines {
			in[v.ID] = true
		}
		tags = slices.DeleteFunc(slices.Clone(tags), func(t store.VineTag) bool {
			return in[t.Issue] || t.Issue == 0 && t.Volume == volume
		})
		if len(tags) == 0 {
			break
		}
	}
	return tags, nil
}

// weigh puts what the comics' numbers say beside what a search by name decided.
// The numbers weren't sure, so they can agree with a match or stop it, not make
// one.
func (w *Worker) weigh(t tagged, d MatchDecision) (MatchDecision, error) {
	if len(t.volumes) == 0 || d.Auto && len(t.volumes) == 1 && t.volumes[0] == d.Volume.ID {
		return d, nil
	}
	list := d.Candidates
	if d.Auto {
		list = []comicvine.Volume{d.Volume}
	}
	for _, id := range slices.Backward(t.volumes) {
		if slices.ContainsFunc(list, func(v comicvine.Volume) bool { return v.ID == id }) {
			continue
		}
		if err := w.room(comicvine.Volumes); err != nil {
			return d, err
		}
		vd, err := w.Client.GetVolume(id)
		if comicvine.Outage(err) {
			return d, w.note(err)
		}
		if err == nil {
			list = append([]comicvine.Volume{vd.Volume}, list...)
		}
	}
	return MatchDecision{Candidates: list}, nil
}

// room is comicvine.ErrSpent when the hour's questions of these kinds are used
// up but for those kept for people.
func (w *Worker) room(kinds ...comicvine.Kind) error {
	for _, k := range kinds {
		if w.Client.Available(k) < peopleReserve {
			w.free.Store(w.Client.FreeAt(k, peopleReserve).UnixMilli())
			return comicvine.ErrSpent
		}
	}
	return nil
}

// usable is whether a volume can be applied without asking: ComicVine still has
// it, and nobody typed another year for the series than it began in. With such a
// year the numbers may be wrong, and it's for a person to say.
func (w *Worker) usable(series *store.Series, volume int) (bool, error) {
	if err := w.room(comicvine.Volumes); err != nil {
		return false, err
	}
	vd, err := w.Client.GetVolume(volume)
	if comicvine.Outage(err) {
		return false, w.note(err)
	}
	if err != nil {
		return false, nil
	}
	typed, err := w.Store.YearTyped(series.ID)
	if err != nil {
		return false, err
	}
	off := vd.StartYear - series.Year
	return !typed || vd.StartYear == 0 || off >= -1 && off <= 1, nil
}

func spent(err error) bool { return errors.Is(err, comicvine.ErrSpent) }

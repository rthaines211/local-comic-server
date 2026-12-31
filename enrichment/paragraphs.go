package enrichment

import (
	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/store"
)

// fixParagraphs gives descriptions and summaries that older versions saved on one line
// their paragraphs back, once, from what ComicVine answered before. It asks for
// nothing, and what someone typed stays.
func (w *Worker) fixParagraphs() error {
	const job = "paragraphs from comicvine"
	if done, err := w.Store.Done(job); err != nil || done {
		return err
	}
	all, err := w.Store.ListSeriesEnrichmentMap()
	if err != nil {
		return err
	}
	for id, e := range all {
		if e.VolumeID == 0 {
			continue
		}
		var texts []store.Respelled
		if v := w.Client.SavedVolume(e.VolumeID); v != nil {
			texts = append(texts, store.Respelled{Was: comicvine.StripToLine(v.Description), Is: v.Description})
		}
		for _, i := range w.Client.SavedIssues(e.VolumeID) {
			texts = append(texts, store.Respelled{Issue: i.ID, Was: comicvine.StripToLine(i.Summary), Is: i.Summary})
		}
		if err := w.Store.Respell(id, texts); err != nil {
			return err
		}
	}
	return w.Store.MarkDone(job)
}

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The log says what was asked, never about which comic.
func TestTheLogDoesntSayWhichComic(t *testing.T) {
	srv := &Server{}
	mux := http.NewServeMux()
	for _, rt := range srv.routes() {
		mux.HandleFunc(rt.pattern, rt.handler)
	}
	id := pathToID("Secret/Secret 001.cbz")
	for asked, want := range map[string]string{
		"GET /comics/" + id + "/pages/12":           "/comics/{id}/pages/12",
		"HEAD /comics/" + id + "/pages/12":          "/comics/{id}/pages/12",
		"GET /comics/" + id + "/pages/12/thumbnail": "/comics/{id}/pages/12/thumbnail",
		"GET /comics/" + id + "/manifest":           "/comics/{id}/manifest",
		"GET /comics/" + id + "/download":           "/comics/{id}/download",
		"GET /library/" + id:                        "/library/{id}",
		"GET /library/" + id + "/cover":             "/library/{id}/cover",
		"GET /opds/download/" + id:                  "/opds/download/{id}",
		"GET /creators/issues/" + id:                "/creators/issues/{comicId}",
		"GET /comics/" + id + "/nothing":            "/comics/…",
		"GET /comics/" + id:                         "/comics/…",
		"GET /library":                              "/library",
		"GET /library/refresh/status":               "/library/refresh/status",
		"GET /facets/writer":                        "/facets/writer",
		"GET /":                                     "/",
		"GET /favicon.ico":                          "/favicon.ico",
		"PUT /reading/x":                            "/reading/x",
	} {
		method, path, _ := strings.Cut(asked, " ")
		if got := withoutComic(httptest.NewRequest(method, path, nil), mux); got != want {
			t.Errorf("%s is logged as %s, want %s", asked, got, want)
		}
	}
}

func TestComicsServedAreForgotten(t *testing.T) {
	srv := &Server{}
	srv.servedComics.Store("old", time.Now().Add(-servedFor).UnixNano())
	srv.servedComics.Store("now", time.Now().UnixNano())
	srv.forgetServed()
	if _, ok := srv.servedComics.Load("old"); ok {
		t.Error("the old one is still known")
	}
	if _, ok := srv.servedComics.Load("now"); !ok {
		t.Error("the one being read is gone")
	}
}

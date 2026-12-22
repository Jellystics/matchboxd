package letterboxd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

const maintenancePage = `<html><body><h1>Letterboxd is down for maintenance</h1></body></html>`

func TestParse_UnrecognisedPagesAreErrors(t *testing.T) {
	body := []byte(maintenancePage)
	if _, err := parseFilmGrid(body); !errors.Is(err, ErrUpstream) {
		t.Errorf("grid: err = %v, want ErrUpstream", err)
	}
	if _, err := parseListsPage(body); !errors.Is(err, ErrUpstream) {
		t.Errorf("lists: err = %v, want ErrUpstream", err)
	}
	if _, err := parseFilm("x", body); !errors.Is(err, ErrUpstream) {
		t.Errorf("film: err = %v, want ErrUpstream", err)
	}
}

// A member without any film or list is not an error.
func TestParse_EmptyMemberPages(t *testing.T) {
	body := []byte(`<html><body class="screen-member-child-page" data-owner="bob"><div id="content"></div></body></html>`)
	p, err := parseFilmGrid(body)
	if err != nil || len(p.Films) != 0 || p.Private {
		t.Errorf("grid = %+v, %v; want an empty public page", p, err)
	}
	l, err := parseListsPage(body)
	if err != nil || len(l.Lists) != 0 {
		t.Errorf("lists = %+v, %v; want none", l, err)
	}
}

// Films that are announced but not found mean the markup changed: it is
// reported, and not cached as an empty source.
func TestFilms_ChangedMarkupIsAnErrorAndNotCached(t *testing.T) {
	pages := map[string]string{
		"/paged/films/": `<html><body class="screen-member-child-page"><div class="poster-grid"></div>
			<div class="paginate-pages"><a href="/paged/films/page/2/">2</a></div></body></html>`,
		"/counted/watchlist/": `<html><body class="screen-member-child-page">
			<span class="js-watchlist-count">12&nbsp;films</span></body></html>`,
		"/down/films/": maintenancePage,
	}
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, pages[r.URL.Path])
	}))
	defer srv.Close()
	c := newClient(srv.URL, time.Minute)

	for _, tc := range [][2]string{{"paged", SourceFilms}, {"counted", SourceWatchlist}, {"down", SourceFilms}} {
		before := hits.Load()
		for range 2 {
			if films, err := c.Films(context.Background(), tc[0], tc[1]); !errors.Is(err, ErrUpstream) {
				t.Errorf("%s: %d films, err = %v; want ErrUpstream", tc[0], len(films), err)
			}
		}
		if got := hits.Load() - before; got != 2 {
			t.Errorf("%s: %d requests, want 2 (errors are not cached)", tc[0], got)
		}
	}
}

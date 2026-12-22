package omdb

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testKey = "SECRETKEY123"

// Request errors are logged: they must not reveal the API key.
func TestRating_ErrorsDoNotLeakTheKey(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer slow.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	for name, url := range map[string]string{"unreachable": closed.URL, "timeout": slow.URL} {
		c := New(testKey)
		c.baseURL = url + "/"
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		_, err := c.Rating(ctx, "tt0111161")
		cancel()
		if err == nil {
			t.Fatalf("%s: no error", name)
		}
		if strings.Contains(err.Error(), testKey) {
			t.Errorf("%s: the error leaks the key: %v", name, err)
		}
		if name == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: the cause is lost: %v", name, err)
		}
	}
}

func TestRating_ParsesAndCaches(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.Write([]byte(`{"Response":"True","imdbRating":"9.3","imdbVotes":"2,900,000"}`))
	}))
	defer srv.Close()
	c := New(testKey)
	c.baseURL = srv.URL + "/"
	for range 2 {
		r, err := c.Rating(context.Background(), "tt0111161")
		if err != nil || r == nil || r.Value != 9.3 || r.Votes != 2_900_000 {
			t.Fatalf("Rating = %+v, %v", r, err)
		}
	}
	if hits != 1 {
		t.Errorf("%d requests, want 1", hits)
	}
}

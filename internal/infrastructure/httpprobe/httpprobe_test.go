package httpprobe

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestProbe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusNoContent)
		case "/redirect":
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		case "/slow":
			time.Sleep(200 * time.Millisecond)
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	p := New(100 * time.Millisecond)
	ctx := context.Background()

	for path, ok := range map[string]bool{"/ok": true, "/redirect": true, "/down": false, "/slow": false} {
		err := p.Probe(ctx, srv.URL+path)
		if (err == nil) != ok {
			t.Errorf("Probe(%s) = %v, want ok=%v", path, err, ok)
		}
	}
}

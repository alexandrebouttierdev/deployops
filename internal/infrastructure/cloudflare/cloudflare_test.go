package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"deployops/internal/domain/dnsprovider"
)

const token = "cf-test-token-0123456789abcdef"

// fakeAPI is an in-memory double of the Cloudflare API.
type fakeAPI struct {
	mu      sync.Mutex
	zones   map[string]string // name → id
	records map[string]record // id → record
	next    int
	calls   []string
}

func newFakeAPI() *fakeAPI {
	return &fakeAPI{zones: map[string]string{"example.com": "zone-ex"}, records: map[string]record{}}
}

func (f *fakeAPI) reply(w http.ResponseWriter, status int, result any, errs ...string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	var e []map[string]any
	for _, m := range errs {
		e = append(e, map[string]any{"code": 1000, "message": m})
	}
	if e == nil {
		e = []map[string]any{}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": status < 300, "errors": e, "result": result})
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	switch r.Header.Get("Authorization") {
	case "Bearer " + token:
	case "Bearer revoked-token-0123456789":
		f.reply(w, http.StatusOK, map[string]string{"status": "disabled"})
		return
	default:
		f.reply(w, http.StatusForbidden, nil, "Authentication error")
		return
	}
	path := r.URL.Path
	switch {
	case path == "/user/tokens/verify":
		f.reply(w, http.StatusOK, map[string]string{"status": "active"})
	case path == "/zones":
		var out []map[string]string
		if id, ok := f.zones[r.URL.Query().Get("name")]; ok {
			out = append(out, map[string]string{"id": id, "name": r.URL.Query().Get("name")})
		}
		f.reply(w, http.StatusOK, out)
	case strings.HasPrefix(path, "/zones/zone-ex/dns_records"):
		id := strings.TrimPrefix(strings.TrimPrefix(path, "/zones/zone-ex/dns_records"), "/")
		switch r.Method {
		case http.MethodGet:
			out := []record{}
			for _, rec := range f.records {
				if rec.Type == r.URL.Query().Get("type") && rec.Name == r.URL.Query().Get("name") {
					out = append(out, rec)
				}
			}
			f.reply(w, http.StatusOK, out)
		case http.MethodPost, http.MethodPut:
			var rec record
			if err := json.NewDecoder(r.Body).Decode(&rec); err != nil {
				f.reply(w, http.StatusBadRequest, nil, "bad json")
				return
			}
			if rec.Content == "invalid" {
				f.reply(w, http.StatusBadRequest, nil, "Content for A record is invalid.")
				return
			}
			if r.Method == http.MethodPost {
				f.next++
				rec.ID = fmt.Sprintf("rec-%d", f.next)
			} else {
				if _, ok := f.records[id]; !ok {
					f.reply(w, http.StatusNotFound, nil, "Record not found")
					return
				}
				rec.ID = id
			}
			f.records[rec.ID] = rec
			f.reply(w, http.StatusOK, rec)
		case http.MethodDelete:
			if _, ok := f.records[id]; !ok {
				f.reply(w, http.StatusNotFound, nil, "Record not found")
				return
			}
			delete(f.records, id)
			f.reply(w, http.StatusOK, map[string]string{"id": id})
		}
	default:
		f.reply(w, http.StatusNotFound, nil, "not found")
	}
}

func setup(t *testing.T) (*Client, *fakeAPI) {
	t.Helper()
	api := newFakeAPI()
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	return New(srv.URL), api
}

func TestVerifyToken(t *testing.T) {
	c, _ := setup(t)
	ctx := context.Background()
	if err := c.VerifyToken(ctx, token); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"wrong-token-0123456789", "revoked-token-0123456789"} {
		err := c.VerifyToken(ctx, bad)
		if !errors.Is(err, dnsprovider.ErrUnauthorized) {
			t.Fatalf("%s: %v", bad, err)
		}
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("token leaked in error: %v", err)
		}
	}
}

func TestFindZone(t *testing.T) {
	c, api := setup(t)
	ctx := context.Background()
	for _, h := range []string{"example.com", "app.example.com", "a.b.example.com", "*.preview.example.com"} {
		if id, err := c.FindZone(ctx, token, h); err != nil || id != "zone-ex" {
			t.Errorf("%s: %q %v", h, id, err)
		}
	}
	if _, err := c.FindZone(ctx, token, "app.other.org"); !errors.Is(err, dnsprovider.ErrZoneNotFound) {
		t.Fatalf("unknown zone: %v", err)
	}
	// app.other.org then other.org; never the bare TLD.
	n := 0
	for _, call := range api.calls {
		if call == "GET /zones" {
			n++
		}
	}
	if n != 1+2+3+2+2 {
		t.Fatalf("zone lookups: %d", n)
	}
}

func TestRecords(t *testing.T) {
	c, api := setup(t)
	ctx := context.Background()
	rec, err := c.CreateRecord(ctx, token, "zone-ex", dnsprovider.ProviderRecord{
		Type: "A", Name: "app.example.com", Content: "203.0.113.10", Comment: "deployops:x",
	})
	if err != nil || rec.ID == "" || rec.TTL != 1 || rec.Proxied {
		t.Fatalf("create %+v %v", rec, err)
	}
	if _, err := c.CreateRecord(ctx, token, "zone-ex", dnsprovider.ProviderRecord{Type: "TXT", Name: "_acme-challenge.app.example.com", Content: "v"}); err != nil {
		t.Fatal(err)
	}
	if api.records["rec-2"].Proxied != nil {
		t.Fatal("proxied sent for a TXT record")
	}
	list, err := c.ListRecords(ctx, token, "zone-ex", "A", "app.example.com")
	if err != nil || len(list) != 1 || list[0].Comment != "deployops:x" {
		t.Fatalf("list %+v %v", list, err)
	}
	rec.Content = "203.0.113.11"
	if got, err := c.UpdateRecord(ctx, token, "zone-ex", rec); err != nil || got.Content != "203.0.113.11" {
		t.Fatalf("update %+v %v", got, err)
	}
	_, err = c.CreateRecord(ctx, token, "zone-ex", dnsprovider.ProviderRecord{Type: "A", Name: "x.example.com", Content: "invalid"})
	if err == nil || !strings.Contains(err.Error(), "Content for A record is invalid") {
		t.Fatalf("api error message: %v", err)
	}
	if err := c.DeleteRecord(ctx, token, "zone-ex", rec.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteRecord(ctx, token, "zone-ex", rec.ID); err != nil {
		t.Fatal("deleting a deleted record must succeed:", err)
	}
	if err := c.DeleteRecord(ctx, token, "zone-ex", "../../user"); err == nil {
		t.Fatal("path injection accepted")
	}
	if _, err := c.ListRecords(ctx, "wrong-token-0123456789", "zone-ex", "A", "x"); !errors.Is(err, dnsprovider.ErrUnauthorized) {
		t.Fatalf("unauthorized: %v", err)
	}
}

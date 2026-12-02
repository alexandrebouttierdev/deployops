package dnsproviders

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/dnsprovider"
	"deployops/internal/domain/route"
	"deployops/internal/domain/user"
)

const goodToken = "cf-good-token-0123456789abcdef"

// --- fakes -----------------------------------------------------------

type fakeStore struct {
	providers map[uuid.UUID]dnsprovider.Provider
	tokens    map[uuid.UUID][]byte
	records   map[uuid.UUID]dnsprovider.Record
}

func newStore() *fakeStore {
	return &fakeStore{providers: map[uuid.UUID]dnsprovider.Provider{}, tokens: map[uuid.UUID][]byte{}, records: map[uuid.UUID]dnsprovider.Record{}}
}

func (f *fakeStore) CreateProvider(_ context.Context, p dnsprovider.Provider, enc []byte) (dnsprovider.Provider, error) {
	for _, e := range f.providers {
		if e.Name == p.Name {
			return p, dnsprovider.ErrNameTaken
		}
	}
	p.Status = dnsprovider.StatusActive
	f.providers[p.ID], f.tokens[p.ID] = p, enc
	return p, nil
}
func (f *fakeStore) ListProviders(context.Context) ([]dnsprovider.Provider, error) {
	var out []dnsprovider.Provider
	for _, p := range f.providers {
		out = append(out, p)
	}
	return out, nil
}
func (f *fakeStore) GetProvider(_ context.Context, id uuid.UUID) (dnsprovider.Provider, []byte, error) {
	p, ok := f.providers[id]
	if !ok {
		return p, nil, dnsprovider.ErrNotFound
	}
	return p, f.tokens[id], nil
}
func (f *fakeStore) RenameProvider(_ context.Context, id uuid.UUID, name string, _ time.Time) (dnsprovider.Provider, error) {
	p := f.providers[id]
	p.Name = name
	f.providers[id] = p
	return p, nil
}
func (f *fakeStore) ReplaceToken(_ context.Context, id uuid.UUID, enc []byte, _ time.Time) (dnsprovider.Provider, error) {
	f.tokens[id] = enc
	p := f.providers[id]
	p.Status, p.LastError = dnsprovider.StatusActive, ""
	f.providers[id] = p
	return p, nil
}
func (f *fakeStore) RecordVerification(_ context.Context, id uuid.UUID, st dnsprovider.Status, msg string, _ time.Time) (dnsprovider.Provider, error) {
	p := f.providers[id]
	p.Status, p.LastError = st, msg
	f.providers[id] = p
	return p, nil
}
func (f *fakeStore) DeleteProvider(_ context.Context, id uuid.UUID) error {
	for _, r := range f.records {
		if r.ProviderID == id {
			return dnsprovider.ErrInUse
		}
	}
	if _, ok := f.providers[id]; !ok {
		return dnsprovider.ErrNotFound
	}
	delete(f.providers, id)
	return nil
}
func (f *fakeStore) CreateRecord(_ context.Context, r dnsprovider.Record, _ time.Time) (dnsprovider.Record, error) {
	r.ID = uuid.New()
	f.records[r.ID] = r
	return r, nil
}
func (f *fakeStore) ListDomainRecords(_ context.Context, id uuid.UUID) ([]dnsprovider.Record, error) {
	var out []dnsprovider.Record
	for _, r := range f.records {
		if r.DomainID == id {
			out = append(out, r)
		}
	}
	return out, nil
}
func (f *fakeStore) ListOrphanRecords(context.Context, int) ([]dnsprovider.Record, error) {
	return f.ListDomainRecords(context.Background(), uuid.Nil)
}
func (f *fakeStore) UpdateRecordContent(_ context.Context, id uuid.UUID, c string, _ time.Time) error {
	r := f.records[id]
	r.Content = c
	f.records[id] = r
	return nil
}
func (f *fakeStore) DeleteRecord(_ context.Context, id uuid.UUID) error {
	delete(f.records, id)
	return nil
}

type fakeDomains struct {
	domains map[uuid.UUID]route.Domain
}

func (f *fakeDomains) GetDomain(_ context.Context, id uuid.UUID) (route.Domain, error) {
	d, ok := f.domains[id]
	if !ok {
		return d, route.ErrNotFound
	}
	return d, nil
}
func (f *fakeDomains) SetZone(_ context.Context, id uuid.UUID, zone string) error {
	d := f.domains[id]
	d.ZoneID = zone
	f.domains[id] = d
	return nil
}
func (f *fakeDomains) RecordDNSCheck(_ context.Context, id uuid.UUID, st route.DNSStatus, detail string, at time.Time) (route.Domain, error) {
	d := f.domains[id]
	d.DNSStatus, d.DNSDetail, d.DNSCheckedAt = st, detail, &at
	f.domains[id] = d
	return d, nil
}

// fakeAPI is an in-memory Cloudflare with one zone, example.com.
type fakeAPI struct {
	records map[string]dnsprovider.ProviderRecord
	next    int
	down    bool
}

func (f *fakeAPI) check(token string) error {
	if f.down {
		return errors.New("connection refused")
	}
	if token != goodToken {
		return dnsprovider.ErrUnauthorized
	}
	return nil
}
func (f *fakeAPI) VerifyToken(_ context.Context, token string) error { return f.check(token) }
func (f *fakeAPI) FindZone(_ context.Context, token, host string) (string, error) {
	if err := f.check(token); err != nil {
		return "", err
	}
	if strings.HasSuffix(host, "example.com") {
		return "zone-ex", nil
	}
	return "", dnsprovider.ErrZoneNotFound
}
func (f *fakeAPI) ListRecords(_ context.Context, token, _, typ, name string) ([]dnsprovider.ProviderRecord, error) {
	if err := f.check(token); err != nil {
		return nil, err
	}
	var out []dnsprovider.ProviderRecord
	for _, r := range f.records {
		if r.Type == typ && r.Name == name {
			out = append(out, r)
		}
	}
	return out, nil
}
func (f *fakeAPI) CreateRecord(_ context.Context, token, _ string, r dnsprovider.ProviderRecord) (dnsprovider.ProviderRecord, error) {
	if err := f.check(token); err != nil {
		return r, err
	}
	f.next++
	r.ID = fmt.Sprintf("rec-%d", f.next)
	f.records[r.ID] = r
	return r, nil
}
func (f *fakeAPI) UpdateRecord(_ context.Context, token, _ string, r dnsprovider.ProviderRecord) (dnsprovider.ProviderRecord, error) {
	if err := f.check(token); err != nil {
		return r, err
	}
	f.records[r.ID] = r
	return r, nil
}
func (f *fakeAPI) DeleteRecord(_ context.Context, token, _, id string) error {
	if err := f.check(token); err != nil {
		return err
	}
	delete(f.records, id)
	return nil
}

// cipher "encrypts" by prefixing the context, so tests can check both
// that tokens are not stored in clear and that contexts match.
type cipher struct{}

func (cipher) Encrypt(p []byte, ctx string) ([]byte, error) {
	return append([]byte("enc|"+ctx+"|"), rev(p)...), nil
}
func (cipher) Decrypt(c []byte, ctx string) ([]byte, error) {
	prefix := []byte("enc|" + ctx + "|")
	if !bytes.HasPrefix(c, prefix) {
		return nil, errors.New("authentication failed")
	}
	return rev(c[len(prefix):]), nil
}
func rev(b []byte) []byte {
	out := make([]byte, len(b))
	for i := range b {
		out[i] = b[len(b)-1-i]
	}
	return out
}

// --- tests -----------------------------------------------------------

var (
	admin = authz.Principal{UserID: uuid.New(), Role: user.RoleAdministrator}
	dev   = authz.Principal{UserID: uuid.New(), Role: user.RoleDeveloper}
	v4    = netip.MustParseAddr("203.0.113.10")
	v6    = netip.MustParseAddr("2001:db8::10")
)

type fixture struct {
	svc     *Service
	store   *fakeStore
	domains *fakeDomains
	api     *fakeAPI
}

func setup(addrs ...netip.Addr) fixture {
	f := fixture{store: newStore(), domains: &fakeDomains{domains: map[uuid.UUID]route.Domain{}}, api: &fakeAPI{records: map[string]dnsprovider.ProviderRecord{}}}
	f.svc = NewService(f.store, f.domains, f.api, cipher{}, addrs, nil, nil)
	return f
}

func kind(err error) apperror.Kind {
	var e *apperror.Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ""
}

func TestProviderLifecycle(t *testing.T) {
	f := setup()
	ctx := context.Background()
	if _, err := f.svc.Create(ctx, dev, "CF", goodToken); kind(err) != apperror.KindForbidden {
		t.Fatalf("developer create: %v", err)
	}
	if _, err := f.svc.Create(ctx, admin, "CF", "cf-bad-token-0123456789abcdef"); kind(err) != apperror.KindValidation {
		t.Fatalf("rejected token: %v", err)
	}
	if _, err := f.svc.Create(ctx, admin, "CF", "short"); kind(err) != apperror.KindValidation {
		t.Fatalf("malformed token: %v", err)
	}
	f.api.down = true
	if _, err := f.svc.Create(ctx, admin, "CF", goodToken); kind(err) != apperror.KindUnavailable {
		t.Fatalf("cloudflare down: %v", err)
	}
	f.api.down = false
	p, err := f.svc.Create(ctx, admin, " CF ", goodToken)
	if err != nil || p.Name != "CF" {
		t.Fatalf("create %+v %v", p, err)
	}
	if bytes.Contains(f.store.tokens[p.ID], []byte(goodToken)) {
		t.Fatal("token stored in clear text")
	}
	if _, err := f.svc.Create(ctx, admin, "CF", goodToken); kind(err) != apperror.KindConflict {
		t.Fatalf("duplicate: %v", err)
	}
	if list, err := f.svc.List(ctx, dev); err != nil || len(list) != 1 {
		t.Fatalf("list %v %v", list, err)
	}

	// The account loses the token: verification marks it invalid.
	f.store.tokens[p.ID], _ = cipher{}.Encrypt([]byte("cf-revoked-0123456789abcdef"), dnsprovider.TokenContext(p.ID))
	if got, err := f.svc.Verify(ctx, admin, p.ID); err != nil || got.Status != dnsprovider.StatusInvalid || got.LastError == "" {
		t.Fatalf("verify %+v %v", got, err)
	}
	if got, err := f.svc.Update(ctx, admin, p.ID, "Cloudflare prod", goodToken); err != nil || got.Status != dnsprovider.StatusActive || got.Name != "Cloudflare prod" {
		t.Fatalf("update %+v %v", got, err)
	}
	if err := f.svc.Delete(ctx, admin, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(ctx, admin, p.ID); kind(err) != apperror.KindNotFound {
		t.Fatalf("second delete: %v", err)
	}
}

func (f fixture) provider(t *testing.T) uuid.UUID {
	t.Helper()
	p, err := f.svc.Create(context.Background(), admin, "CF-"+uuid.NewString()[:6], goodToken)
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}

func (f fixture) domain(host string, provider uuid.UUID) route.Domain {
	d := route.Domain{ID: uuid.New(), Hostname: host, DNSProviderID: provider, ManageDNS: true, TLS: route.TLSNone}
	f.domains.domains[d.ID] = d
	return d
}

func TestSyncRecords(t *testing.T) {
	f := setup(v4, v6)
	ctx := context.Background()
	prov := f.provider(t)
	d := f.domain("app.example.com", prov)

	if err := f.svc.SyncRecords(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.api.records) != 2 || len(f.store.records) != 2 {
		t.Fatalf("records api=%v db=%v", f.api.records, f.store.records)
	}
	for _, r := range f.api.records {
		if r.Comment != dnsprovider.ManagedComment(d.ID) || r.Name != "app.example.com" {
			t.Fatalf("record %+v", r)
		}
	}
	if f.domains.domains[d.ID].ZoneID != "zone-ex" {
		t.Fatal("zone not remembered")
	}
	// Idempotent.
	if err := f.svc.SyncRecords(ctx, d.ID); err != nil || len(f.api.records) != 2 || f.api.next != 2 {
		t.Fatalf("second sync: %v, %d records, %d created", err, len(f.api.records), f.api.next)
	}

	// Address change: the old record is replaced.
	f.svc.addrs = []netip.Addr{netip.MustParseAddr("203.0.113.20"), v6}
	if err := f.svc.SyncRecords(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	var contents []string
	for _, r := range f.api.records {
		contents = append(contents, r.Content)
	}
	if len(f.api.records) != 2 || !strings.Contains(strings.Join(contents, ","), "203.0.113.20") || strings.Contains(strings.Join(contents, ","), "203.0.113.10") {
		t.Fatalf("after change %v", contents)
	}

	// Management turned off: records deleted.
	d = f.domains.domains[d.ID]
	d.ManageDNS = false
	f.domains.domains[d.ID] = d
	if err := f.svc.SyncRecords(ctx, d.ID); err != nil || len(f.api.records) != 0 || len(f.store.records) != 0 {
		t.Fatalf("off: %v api=%v db=%v", err, f.api.records, f.store.records)
	}
	// Unknown domain: nothing to do.
	if err := f.svc.SyncRecords(ctx, uuid.New()); err != nil {
		t.Fatal(err)
	}
}

func TestSyncRecordsConflictsAndAdoption(t *testing.T) {
	f := setup(v4)
	ctx := context.Background()
	prov := f.provider(t)
	d := f.domain("taken.example.com", prov)
	f.api.records["foreign"] = dnsprovider.ProviderRecord{ID: "foreign", Type: "A", Name: "taken.example.com", Content: "198.51.100.1"}

	err := f.svc.SyncRecords(ctx, d.ID)
	if !errors.Is(err, ErrPermanent) {
		t.Fatalf("conflict: %v", err)
	}
	if got := f.domains.domains[d.ID]; got.DNSStatus != route.DNSError || !strings.Contains(got.DNSDetail, "n'est pas géré par DeployOps") {
		t.Fatalf("state %+v", got)
	}
	if _, ok := f.api.records["foreign"]; !ok || len(f.api.records) != 1 {
		t.Fatal("foreign record touched")
	}

	// A record created by us but not recorded (crash) is adopted.
	a := f.domain("adopt.example.com", prov)
	f.api.records["ours"] = dnsprovider.ProviderRecord{ID: "ours", Type: "A", Name: "adopt.example.com", Content: v4.String(), Comment: dnsprovider.ManagedComment(a.ID)}
	if err := f.svc.SyncRecords(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	recs, _ := f.store.ListDomainRecords(ctx, a.ID)
	if len(recs) != 1 || recs[0].ProviderRecordID != "ours" || f.api.next != 0 {
		t.Fatalf("adoption %+v (created %d)", recs, f.api.next)
	}

	// Zone outside the account: permanent.
	o := f.domain("app.other.org", prov)
	if err := f.svc.SyncRecords(ctx, o.ID); !errors.Is(err, ErrPermanent) {
		t.Fatalf("zone: %v", err)
	}
	// No public address: nothing created, state explains why.
	g := setup()
	gp := g.provider(t)
	gd := g.domain("noaddr.example.com", gp)
	if err := g.svc.SyncRecords(ctx, gd.ID); err != nil || g.domains.domains[gd.ID].DNSStatus != route.DNSError {
		t.Fatalf("no address: %v %+v", err, g.domains.domains[gd.ID])
	}
	// Transient failure: retryable.
	f.api.down = true
	n := f.domain("down.example.com", prov)
	if err := f.svc.SyncRecords(ctx, n.ID); err == nil || errors.Is(err, ErrPermanent) {
		t.Fatalf("transient: %v", err)
	}
}

func TestCleanupOrphansAndChallenges(t *testing.T) {
	f := setup(v4)
	ctx := context.Background()
	prov := f.provider(t)
	d := f.domain("gone.example.com", prov)
	if err := f.svc.SyncRecords(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	// The domain is deleted: its record becomes an orphan.
	for id, r := range f.store.records {
		r.DomainID = uuid.Nil
		f.store.records[id] = r
	}
	delete(f.domains.domains, d.ID)
	if n, err := f.svc.CleanupOrphans(ctx); err != nil || n != 1 || len(f.api.records) != 0 || len(f.store.records) != 0 {
		t.Fatalf("cleanup %d %v", n, err)
	}

	w := route.Domain{ID: uuid.New(), Hostname: "*.preview.example.com", DNSProviderID: prov, TLS: route.TLSDNS01}
	f.domains.domains[w.ID] = w
	c, err := f.svc.PresentChallenge(ctx, w, "_acme-challenge.preview.example.com", "digest")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.api.records) != 1 {
		t.Fatal("challenge record not created")
	}
	for _, r := range f.api.records {
		if r.Type != "TXT" || r.Content != "digest" || r.Name != "_acme-challenge.preview.example.com" {
			t.Fatalf("challenge record %+v", r)
		}
	}
	if err := f.svc.CleanUpChallenge(ctx, c); err != nil || len(f.api.records) != 0 {
		t.Fatalf("cleanup challenge %v", err)
	}
	if _, err := f.svc.PresentChallenge(ctx, route.Domain{ID: uuid.New(), Hostname: "x.example.com"}, "_acme-challenge.x.example.com", "v"); err == nil {
		t.Fatal("challenge without provider accepted")
	}
}

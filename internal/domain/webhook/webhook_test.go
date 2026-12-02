package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"testing"

	"deployops/internal/domain/git"
)

const secret = "whsec_test_value"

func sign(body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func headers(kv ...string) http.Header {
	h := http.Header{}
	for i := 0; i+1 < len(kv); i += 2 {
		h.Set(kv[i], kv[i+1])
	}
	return h
}

const ghPush = `{"ref":"refs/heads/main","after":"6dcb09b5b57875f334f61aebed695e2e4193db5e","deleted":false,"repository":{"id":1296269,"full_name":"octocat/Hello-World"}}`

func TestGitHubSignature(t *testing.T) {
	ok := headers("X-Hub-Signature-256", sign(ghPush))
	if err := Authenticate(git.GitHub, ok, []byte(ghPush), secret); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		h    http.Header
		body string
		sec  string
	}{
		"missing header":  {headers(), ghPush, secret},
		"sha1 only":       {headers("X-Hub-Signature", "sha1=abc"), ghPush, secret},
		"bad hex":         {headers("X-Hub-Signature-256", "sha256=zz"), ghPush, secret},
		"short signature": {headers("X-Hub-Signature-256", "sha256=abcd"), ghPush, secret},
		"altered body":    {ok, ghPush + " ", secret},
		"other secret":    {ok, ghPush, "other"},
	}
	for name, c := range cases {
		if err := Authenticate(git.GitHub, c.h, []byte(c.body), c.sec); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("%s: error = %v", name, err)
		}
	}
}

func TestGitLabToken(t *testing.T) {
	if err := Authenticate(git.GitLab, headers("X-Gitlab-Token", secret), nil, secret); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{"", "wrong", secret + "x"} {
		if err := Authenticate(git.GitLab, headers("X-Gitlab-Token", tok), nil, secret); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("token %q accepted", tok)
		}
	}
	if err := Authenticate("bitbucket", headers(), nil, secret); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("unknown providers must be rejected")
	}
}

func TestParseGitHub(t *testing.T) {
	ev, err := Parse(git.GitHub, headers("X-GitHub-Event", "push", "X-GitHub-Delivery", "72d3162e-cc78-11e3-81ab-4c9367dc0958"), []byte(ghPush))
	if err != nil {
		t.Fatal(err)
	}
	want := Event{DeliveryID: "72d3162e-cc78-11e3-81ab-4c9367dc0958", Kind: KindPush, RepositoryID: "1296269", Branch: "main", CommitSHA: "6dcb09b5b57875f334f61aebed695e2e4193db5e"}
	if ev != want {
		t.Fatalf("event = %+v", ev)
	}

	ping, err := Parse(git.GitHub, headers("X-GitHub-Event", "ping", "X-GitHub-Delivery", "d1"), []byte(`{"zen":"x"}`))
	if err != nil || ping.Kind != "ping" || ping.Branch != "" {
		t.Fatalf("ping = %+v, %v", ping, err)
	}

	del, _ := Parse(git.GitHub, headers("X-GitHub-Event", "push", "X-GitHub-Delivery", "d2"),
		[]byte(`{"ref":"refs/heads/old","after":"0000000000000000000000000000000000000000","deleted":true,"repository":{"id":1}}`))
	if !del.Deleted || del.Branch != "old" {
		t.Fatalf("deletion = %+v", del)
	}
	tag, _ := Parse(git.GitHub, headers("X-GitHub-Event", "push", "X-GitHub-Delivery", "d3"),
		[]byte(`{"ref":"refs/tags/v1.0","after":"abc","repository":{"id":1}}`))
	if !tag.Tag || tag.Branch != "" {
		t.Fatalf("tag = %+v", tag)
	}

	if _, err := Parse(git.GitHub, headers("X-GitHub-Event", "push"), []byte(ghPush)); !errors.Is(err, ErrMissingDelivery) {
		t.Fatalf("missing delivery = %v", err)
	}
	if _, err := Parse(git.GitHub, headers("X-GitHub-Event", "push", "X-GitHub-Delivery", "d4"), []byte(`{"ref":`)); !errors.Is(err, ErrMalformed) {
		t.Fatalf("malformed = %v", err)
	}
}

func TestParseGitLab(t *testing.T) {
	body := `{"object_kind":"push","ref":"refs/heads/develop","after":"da1560886d4f094c3e6c9ef40349f7d38b5d27d7","project_id":15,"project":{"id":15}}`
	ev, err := Parse(git.GitLab, headers("X-Gitlab-Event", "Push Hook", "X-Gitlab-Event-UUID", "13792a34-cac6-4fda-95a8-c58e00a3954e"), []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if ev.Kind != KindPush || ev.RepositoryID != "15" || ev.Branch != "develop" || ev.Deleted || ev.Tag {
		t.Fatalf("event = %+v", ev)
	}
	tag, _ := Parse(git.GitLab, headers("X-Gitlab-Event", "Tag Push Hook", "X-Gitlab-Event-UUID", "u2"), []byte(`{"ref":"refs/tags/v1","after":"abc","project_id":15}`))
	if !tag.Tag {
		t.Fatalf("tag = %+v", tag)
	}
	mr, _ := Parse(git.GitLab, headers("X-Gitlab-Event", "Merge Request Hook", "X-Gitlab-Event-UUID", "u3"), []byte(`{}`))
	if mr.Kind != "Merge Request Hook" {
		t.Fatalf("other events keep their type: %+v", mr)
	}
	if _, err := Parse(git.GitLab, headers("X-Gitlab-Event", "Push Hook", "X-Gitlab-Event-UUID", "u4"), []byte(`{"ref":"refs/heads/x"}`)); !errors.Is(err, ErrMalformed) {
		t.Fatalf("push without project = %v", err)
	}
}

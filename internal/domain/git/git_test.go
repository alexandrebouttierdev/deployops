package git

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"deployops/internal/domain/apperror"
)

func TestParseProviderKind(t *testing.T) {
	for in, want := range map[string]ProviderKind{"github": GitHub, " GitLab ": GitLab} {
		if got, err := ParseProviderKind(in); err != nil || got != want {
			t.Errorf("ParseProviderKind(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := ParseProviderKind("bitbucket"); err == nil {
		t.Fatal("unsupported provider must be rejected")
	}
}

func TestNormalizeAPIURL(t *testing.T) {
	ok := []struct {
		in        string
		kind      ProviderKind
		allowHTTP bool
		want      string
	}{
		{"", GitHub, false, "https://api.github.com"},
		{"", GitLab, false, "https://gitlab.com/api/v4"},
		{" https://GitLab.Example.com/api/v4/ ", GitLab, false, "https://gitlab.example.com/api/v4"},
		{"https://ghe.example.com/api/v3", GitHub, false, "https://ghe.example.com/api/v3"},
		{"http://127.0.0.1:8929/api/v4", GitLab, true, "http://127.0.0.1:8929/api/v4"},
	}
	for _, c := range ok {
		if got, err := NormalizeAPIURL(c.in, c.kind, c.allowHTTP); err != nil || got != c.want {
			t.Errorf("NormalizeAPIURL(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	bad := []string{"gitlab.example.com", "ftp://x.example.com", "http://gitlab.example.com/api/v4",
		"https://user:pw@gitlab.example.com", "https://gitlab.example.com/api?x=1", "https://gitlab.example.com/#f"}
	for _, in := range bad {
		_, err := NormalizeAPIURL(in, GitLab, false)
		if e, ok := apperror.As(err); !ok || e.Details[0].Field != "api_url" {
			t.Errorf("NormalizeAPIURL(%q) = %v, want api_url validation error", in, err)
		}
	}
}

func TestTokenIsRedacted(t *testing.T) {
	tok, err := ParseToken("  glpat-abcdef123456  ")
	if err != nil || tok.Reveal() != "glpat-abcdef123456" {
		t.Fatalf("ParseToken = %q, %v", tok.Reveal(), err)
	}
	for _, s := range []string{fmt.Sprint(tok), fmt.Sprintf("%v %s %#v %+v", tok, tok, tok, struct{ T Token }{tok})} {
		if strings.Contains(s, "glpat") {
			t.Fatalf("token leaked: %s", s)
		}
	}
	for _, bad := range []string{"", "   ", "with space", strings.Repeat("x", MaxTokenLength+1)} {
		if _, err := ParseToken(bad); err == nil {
			t.Errorf("ParseToken(%q) must fail", bad)
		}
	}
}

func TestTokenExpiring(t *testing.T) {
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	soon, later := now.Add(13*24*time.Hour), now.Add(30*24*time.Hour)
	if (Connection{}).TokenExpiringAt(now) {
		t.Fatal("unknown expiry is not expiring")
	}
	if !(Connection{TokenExpiresAt: &soon}).TokenExpiringAt(now) {
		t.Fatal("13 days left must be reported")
	}
	if (Connection{TokenExpiresAt: &later}).TokenExpiringAt(now) {
		t.Fatal("30 days left must not be reported")
	}
}

func TestValidateName(t *testing.T) {
	if n, err := ValidateName("  GitHub perso "); err != nil || n != "GitHub perso" {
		t.Fatalf("ValidateName = %q, %v", n, err)
	}
	for _, bad := range []string{"", "  ", strings.Repeat("é", MaxNameLength+1)} {
		if _, err := ValidateName(bad); err == nil {
			t.Errorf("ValidateName(%q) must fail", bad)
		}
	}
}

func TestPageRequestNormalize(t *testing.T) {
	cases := map[PageRequest]PageRequest{
		{}:                      {Page: 1, PerPage: DefaultPerPage},
		{Page: 3, PerPage: 500}: {Page: 3, PerPage: MaxPerPage},
		{Page: -1, PerPage: 10}: {Page: 1, PerPage: 10},
	}
	for in, want := range cases {
		if got := in.Normalize(); got != want {
			t.Errorf("%+v.Normalize() = %+v, want %+v", in, got, want)
		}
	}
}

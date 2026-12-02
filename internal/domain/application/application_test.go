package application

import (
	"strings"
	"testing"

	"deployops/internal/domain/apperror"
)

func field(err error) string {
	if e, ok := apperror.As(err); ok && len(e.Details) == 1 {
		return e.Details[0].Field
	}
	return ""
}

func TestSlug(t *testing.T) {
	for _, ok := range []string{"api", "mon-api-v2", "a1b", strings.Repeat("a", 40)} {
		if _, err := ValidateSlug(ok); err != nil {
			t.Errorf("ValidateSlug(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", "ab", "Api", "1api", "api-", "-api", "a--b", "api_v2", strings.Repeat("a", 41), "é-api"} {
		if _, err := ValidateSlug(bad); field(err) != "slug" {
			t.Errorf("ValidateSlug(%q) = %v", bad, err)
		}
	}
}

func TestSlugFromName(t *testing.T) {
	cases := map[string]string{
		"Mon API v2":            "mon-api-v2",
		"  Équipe Données  ":    "equipe-donnees",
		"Café -- Crème!!":       "cafe-creme",
		"2048 game":             "app-2048-game",
		strings.Repeat("x", 60): strings.Repeat("x", 40),
		"!!!":                   "",
	}
	for in, want := range cases {
		if got := SlugFromName(in); got != want {
			t.Errorf("SlugFromName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCleanRelativePath(t *testing.T) {
	ok := map[string]string{"": ".", ".": ".", "services/api/": "services/api", "./a/../b": "b", "docker/Dockerfile.prod": "docker/Dockerfile.prod"}
	for in, want := range ok {
		if got, err := CleanRelativePath("build_context", in, "."); err != nil || got != want {
			t.Errorf("CleanRelativePath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"/etc", "..", "../x", "a/../../b", `a\b`, "a\x00b", strings.Repeat("a", 256)} {
		if _, err := CleanRelativePath("build_context", bad, "."); field(err) != "build_context" {
			t.Errorf("CleanRelativePath(%q) = %v", bad, err)
		}
	}
}

func TestBranch(t *testing.T) {
	for _, ok := range []string{"main", "feature/login", "release-1.0", "v2"} {
		if _, err := ValidateBranch("branch", ok); err != nil {
			t.Errorf("ValidateBranch(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", "a b", "a..b", "/a", "a/", "a.lock", "a~1", "a^", "a:b", "-x", "a@{1}", "a//b", "a."} {
		if _, err := ValidateBranch("branch", bad); field(err) != "branch" {
			t.Errorf("ValidateBranch(%q) = %v", bad, err)
		}
	}
}

func TestPortAndHealthCheck(t *testing.T) {
	for _, p := range []int{0, -1, 65536} {
		if field(ValidatePort(p)) != "container_port" {
			t.Errorf("ValidatePort(%d) must fail", p)
		}
	}
	if ValidatePort(8080) != nil {
		t.Fatal("8080 is valid")
	}
	for in, want := range map[string]string{"": "", " /health ": "/health", "/api/ready?full=1": "/api/ready?full=1"} {
		if got, err := ValidateHealthCheckPath(in); err != nil || got != want {
			t.Errorf("ValidateHealthCheckPath(%q) = %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"health", "//evil.example", "/a b", "/a#b"} {
		if _, err := ValidateHealthCheckPath(bad); field(err) != "health_check_path" {
			t.Errorf("ValidateHealthCheckPath(%q) must fail", bad)
		}
	}
}

func TestEnvironmentsAndNames(t *testing.T) {
	if e, err := ParseEnvironment(" Production "); err != nil || e != Production {
		t.Fatalf("ParseEnvironment = %q, %v", e, err)
	}
	if _, err := ParseEnvironment("prod"); field(err) != "environment" {
		t.Fatal("unknown environment must fail")
	}
	if got := ComposeProject("mon-api", Staging); got != "dop-mon-api-staging" {
		t.Fatalf("ComposeProject = %q", got)
	}
	if n := len(ComposeProject(strings.Repeat("a", 40), Development)); n > 63 {
		t.Fatalf("project name length %d exceeds 63", n)
	}
	if _, err := ValidateName(""); field(err) != "name" {
		t.Fatal("empty name must fail")
	}
	if _, err := ValidateDescription(strings.Repeat("é", 501)); field(err) != "description" {
		t.Fatal("long description must fail")
	}
}

func TestFilterNormalize(t *testing.T) {
	f := Filter{Search: "  api ", PerPage: 1000}.Normalize()
	if f.Search != "api" || f.Page != 1 || f.PerPage != MaxPerPage {
		t.Fatalf("Normalize = %+v", f)
	}
}

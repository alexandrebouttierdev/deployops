package docker

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden files")

const imageID = "sha256:bf90d16ff4787ad01d1b6030b87cf90610c38cf145d33311d2a064be46af88d2"

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden file (run with -update): %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s differs from golden file:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

func TestRenderFull(t *testing.T) {
	got, err := Render(ComposeSpec{
		Project: "dop-mon-api-production",
		Image:   imageID,
		EnvKeys: []string{"PORT", "DATABASE_URL", "API_TOKEN"},
		Labels: map[string]string{
			"io.deployops.application": "1d3c8a9e-0000-4000-8000-0000000000bb",
			"io.deployops.environment": "production",
			"io.deployops.deployment":  "6f1c2a52-0000-4000-8000-0000000000aa",
			"io.deployops.commit":      "6dcb09b5b57875f334f61aebed695e2e4193db5e",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "compose-full.yaml", got)
}

func TestRenderMinimal(t *testing.T) {
	got, err := Render(ComposeSpec{Project: "dop-api-staging", Image: imageID})
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "compose-minimal.yaml", got)
}

func TestRenderNeverContainsValues(t *testing.T) {
	got, err := Render(ComposeSpec{Project: "dop-a-b", Image: imageID, EnvKeys: []string{"SECRET"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `"SECRET": "${DOPENV_SECRET}"`) {
		t.Fatalf("variables must reference the process environment:\n%s", got)
	}
	env := ComposeEnv(map[string]string{"SECRET": "s3cr3t", "PATH": "/evil"})
	if strings.Join(env, ",") != "DOPENV_PATH=/evil,DOPENV_SECRET=s3cr3t" {
		t.Fatalf("ComposeEnv = %v (must be namespaced)", env)
	}
}

func TestRenderRejectsInvalidInput(t *testing.T) {
	cases := map[string]ComposeSpec{
		"project": {Project: "Bad Project", Image: imageID},
		"image":   {Project: "dop-a", Image: "deployops/a:latest"},
		"env key": {Project: "dop-a", Image: imageID, EnvKeys: []string{"A-B"}},
		"label":   {Project: "dop-a", Image: imageID, Labels: map[string]string{"Bad Label": "x"}},
		"newline": {Project: "dop-a\nprivileged: true", Image: imageID},
	}
	for name, spec := range cases {
		if _, err := Render(spec); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
}

func TestQuotedValuesCannotInjectYAML(t *testing.T) {
	got, err := Render(ComposeSpec{Project: "dop-a", Image: imageID, Labels: map[string]string{"io.deployops.commit": "x\"\nprivileged: true"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "\nprivileged: true") {
		t.Fatalf("label value escaped its scalar:\n%s", got)
	}
}

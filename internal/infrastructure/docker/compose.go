// Package docker drives the Docker CLI for the pipeline: builds through the
// dedicated BuildKit builder (ADR-008), Compose projects and images
// (ADR-009). Commands are run with cmdexec, never through a shell.
package docker

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ComposeSpec describes the project generated for an application
// environment.
type ComposeSpec struct {
	Project string
	// Image is the immutable image reference (image ID).
	Image string
	// EnvKeys lists the variable names; values are given to the
	// docker compose process, never written in the file.
	EnvKeys []string
	Labels  map[string]string
}

// EnvPrefix namespaces variable values in the docker compose process
// environment, so that an application variable named PATH or DOCKER_HOST
// cannot change how docker compose itself runs.
const EnvPrefix = "DOPENV_"

var (
	projectPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	envKeyPattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	labelPattern   = regexp.MustCompile(`^[a-z0-9.-]+$`)
	imagePattern   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// q quotes a YAML scalar. Go double-quoted strings are valid YAML
// double-quoted scalars for the escapes strconv.Quote produces.
func q(s string) string { return strconv.Quote(s) }

// Render returns the Compose file of spec (ADR-009): deterministic, with
// every value quoted and no variable value in it.
func Render(spec ComposeSpec) ([]byte, error) {
	if !projectPattern.MatchString(spec.Project) {
		return nil, fmt.Errorf("invalid compose project name %q", spec.Project)
	}
	if !imagePattern.MatchString(spec.Image) {
		return nil, fmt.Errorf("invalid image reference %q", spec.Image)
	}
	keys := slices.Clone(spec.EnvKeys)
	slices.Sort(keys)
	for _, k := range keys {
		if !envKeyPattern.MatchString(k) {
			return nil, fmt.Errorf("invalid variable name %q", k)
		}
	}
	labels := make([]string, 0, len(spec.Labels))
	for k := range spec.Labels {
		if !labelPattern.MatchString(k) {
			return nil, fmt.Errorf("invalid label %q", k)
		}
		labels = append(labels, k)
	}
	slices.Sort(labels)

	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	w("# Généré par DeployOps : ne pas modifier, chaque déploiement le remplace.")
	w("name: %s", q(spec.Project))
	w("services:")
	w("  app:")
	w("    image: %s", q(spec.Image))
	w("    restart: unless-stopped")
	if len(keys) > 0 {
		w("    environment:")
		for _, k := range keys {
			// ${…} is resolved by docker compose from its own environment;
			// $$ cannot appear in a value: interpolation does not recurse.
			w("      %s: %s", q(k), q("${"+EnvPrefix+k+"}"))
		}
	}
	if len(labels) > 0 {
		w("    labels:")
		for _, k := range labels {
			w("      %s: %s", q(k), q(spec.Labels[k]))
		}
	}
	w("    security_opt:")
	w("      - %s", q("no-new-privileges:true"))
	w("    logging:")
	w("      driver: json-file")
	w("      options:")
	w("        max-size: %s", q("10m"))
	w("        max-file: %s", q("3"))
	w("    networks:")
	w("      default:")
	// Unique alias targeted by Traefik, which is attached to the networks
	// of several projects that all have an "app" service (ADR-010).
	w("        aliases:")
	w("          - %s", q(spec.Project))
	w("networks:")
	w("  default:")
	w("    name: %s", q(spec.Project))
	return []byte(b.String()), nil
}

// ComposeEnv returns the docker compose process variables carrying the
// values of vars.
func ComposeEnv(vars map[string]string) []string {
	out := make([]string, 0, len(vars))
	for k, v := range vars {
		out = append(out, EnvPrefix+k+"="+v)
	}
	slices.Sort(out)
	return out
}

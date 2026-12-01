package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestSecretIsNeverPrinted(t *testing.T) {
	s := Secret("hunter2")

	var logs bytes.Buffer
	slog.New(slog.NewJSONHandler(&logs, nil)).Info("cfg", "password", s, "nested", struct{ P Secret }{s})
	js, _ := json.Marshal(map[string]Secret{"p": s})

	outputs := map[string]string{
		"%s":   fmt.Sprintf("%s", s),
		"%v":   fmt.Sprintf("%v", s),
		"%+v":  fmt.Sprintf("%+v", struct{ P Secret }{s}),
		"%#v":  fmt.Sprintf("%#v", s),
		"slog": logs.String(),
		"json": string(js),
	}
	for name, out := range outputs {
		if strings.Contains(out, "hunter2") {
			t.Errorf("%s output leaks the secret: %s", name, out)
		}
	}
	if s.Reveal() != "hunter2" {
		t.Error("Reveal must return the real value")
	}
}

func TestEmptySecretIsNotMasked(t *testing.T) {
	if Secret("").String() != "" || Secret("").IsSet() {
		t.Error("an unset secret must render empty and report IsSet false")
	}
}

package apperror

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestWrapKeepsCauseOutOfMessage(t *testing.T) {
	cause := errors.New("pq: connection refused to secret-host")
	err := Wrap(KindUnavailable, "service indisponible", cause)

	if err.Message != "service indisponible" {
		t.Fatalf("Message = %q, cause must not leak into it", err.Message)
	}
	if !errors.Is(err, cause) {
		t.Fatal("errors.Is must find the wrapped cause")
	}
}

func TestAsFindsErrorThroughWrapping(t *testing.T) {
	base := New(KindNotFound, "application introuvable")
	wrapped := fmt.Errorf("get application: %w", base)

	got, ok := As(wrapped)
	if !ok {
		t.Fatal("As must find *Error in the chain")
	}
	if got.Kind != KindNotFound {
		t.Fatalf("Kind = %q, want %q", got.Kind, KindNotFound)
	}
}

func TestAsReturnsFalseForPlainErrors(t *testing.T) {
	if _, ok := As(errors.New("boom")); ok {
		t.Fatal("As must not match a plain error")
	}
}

func TestRateLimited(t *testing.T) {
	err := RateLimited("Trop de tentatives.", 30*time.Second)
	if err.Kind != KindRateLimited || err.RetryAfter != 30*time.Second || err.Message != "Trop de tentatives." {
		t.Fatalf("RateLimited = %+v", err)
	}
}

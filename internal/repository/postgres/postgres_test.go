package postgres

import (
	"context"
	"strings"
	"testing"
)

func TestNewPoolInvalidURLDoesNotLeakPassword(t *testing.T) {
	_, err := NewPool(context.Background(), Options{URL: "postgres://user:hunter2@localhost:notaport/db"})
	if err == nil {
		t.Fatal("NewPool must reject an invalid URL")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error leaks the password: %v", err)
	}
}

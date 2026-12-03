// Package audit holds the audit log of sensitive actions (specification
// §17). An entry names who did what on which resource, when, from where
// and with which outcome; it never contains request bodies or secret
// values.
package audit

import (
	"time"

	"github.com/google/uuid"
)

// Outcome of an audited action.
type Outcome string

const (
	Success Outcome = "success"
	Denied  Outcome = "denied"
	Failure Outcome = "failure"
)

// OutcomeOf maps an HTTP status to an outcome.
func OutcomeOf(status int) Outcome {
	switch {
	case status < 400:
		return Success
	case status == 401 || status == 403:
		return Denied
	}
	return Failure
}

// Entry is one audited action.
type Entry struct {
	ID           int64
	OccurredAt   time.Time
	ActorID      uuid.UUID // uuid.Nil for anonymous attempts
	ActorEmail   string
	Action       string // e.g. "application.delete"
	ResourceType string
	ResourceID   string
	Outcome      Outcome
	StatusCode   int
	ClientIP     string
	RequestID    string
	// Details are non-sensitive identifiers (environment, variable name).
	Details map[string]string
}

// Filter selects entries, most recent first.
type Filter struct {
	ActorID      uuid.UUID
	Action       string
	ResourceType string
	ResourceID   string
	Page         int
	PerPage      int
}

// List is a page of entries.
type List struct {
	Items   []Entry
	Page    int
	PerPage int
	Total   int
}

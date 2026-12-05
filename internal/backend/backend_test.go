package backend

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"
)

// The lease of Static never closes Done. Its Cause is empty, and Notified
// does nothing.
func TestStaticLease(t *testing.T) {
	u, _ := url.Parse("http://127.0.0.1:8000")
	l, err := Static{Server: Target{URL: u, APIKey: "k"}}.Acquire(context.Background(), Request{})
	if err != nil {
		t.Fatal(err)
	}
	if l.Target().URL != u || l.Target().APIKey != "k" {
		t.Errorf("target = %+v", l.Target())
	}
	l.Notified()
	l.Notified()
	if l.Cause() != "" {
		t.Errorf("Cause = %q, want an empty text", l.Cause())
	}
	select {
	case <-l.Done():
		t.Error("Done of the static lease closed")
	case <-time.After(50 * time.Millisecond):
	}
	l.Release()
	select {
	case <-l.Done():
		t.Error("Done of the static lease closed after Release")
	default:
	}
}

// A RulesError wraps ErrTemplateRules, also in a second wrap, and gives the
// field of its violation.
func TestRulesError(t *testing.T) {
	var err error = &RulesError{Violation: "memory_limit: the value must be from 16Mi to 1Gi"}
	wrapped := fmt.Errorf("start sandbox: %w", err)
	if !errors.Is(wrapped, ErrTemplateRules) {
		t.Error("the error does not wrap ErrTemplateRules")
	}
	var rules *RulesError
	if !errors.As(wrapped, &rules) || rules.Field() != "memory_limit" {
		t.Errorf("field = %q, want memory_limit", rules.Field())
	}
	if (&RulesError{}).Field() != "" {
		t.Error("an empty violation has a field")
	}
}

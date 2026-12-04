package backend

import (
	"context"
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

package server

import (
	"testing"
	"time"
)

// SetRefusalTimeout changes the time limit of a refusal for one test. Call
// it before the start of the server.
func SetRefusalTimeout(t *testing.T, d time.Duration) {
	old := refusalTimeout
	refusalTimeout = d
	t.Cleanup(func() { refusalTimeout = old })
}

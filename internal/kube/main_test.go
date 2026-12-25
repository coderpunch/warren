package kube

import (
	"os"
	"testing"

	"k8s.io/apimachinery/pkg/watch"
)

// TestMain makes the channel of the simulated watches larger. A simulated
// watch panics with "channel full" when its reader is more than 100 events
// late, and some tests write 1000 objects in sequence. A real API server ends
// such a watch, and the reader starts a new one.
func TestMain(m *testing.M) {
	watch.DefaultChanSize = 10000
	os.Exit(m.Run())
}

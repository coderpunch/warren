package metrics

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

// The metric warren_build_info has the version of the build in its label,
// and the value 1.
func TestBuildInfo(t *testing.T) {
	m := New("1.2.3")
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body, err := io.ReadAll(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	want := `warren_build_info{version="1.2.3"} 1`
	for line := range strings.SplitSeq(string(body), "\n") {
		if line == want {
			return
		}
	}
	t.Errorf("the metrics have no line %q:\n%s", want, body)
}

// The counter of scheduled resets has a label for the result. The gauge of
// due sandboxes reads its function at each scrape.
func TestScheduledResetMetrics(t *testing.T) {
	m := New("1")
	due := 3
	m.SetScheduledResetsDue(func() int { return due })
	m.ScheduledReset("done")
	m.ScheduledReset("done")
	m.ScheduledReset("failed")
	due = 0
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		`warren_scheduled_resets_total{result="done"} 2`,
		`warren_scheduled_resets_total{result="failed"} 1`,
		`warren_scheduled_resets_due 0`,
	} {
		if !strings.Contains(body, want+"\n") {
			t.Errorf("the metrics have no line %q:\n%s", want, body)
		}
	}
	// A nil value is safe.
	var none *Metrics
	none.ScheduledReset("done")
	none.SetScheduledResetsDue(func() int { return 1 })
}

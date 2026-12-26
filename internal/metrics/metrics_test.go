package metrics

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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

// The gauge warren_network_test_proven has one series for each class of the
// result of its function, at each scrape: 1 for a class with the proof, and
// 0 for a class with none. The empty label is the class "no value". A class
// that is not in the result has no series (docs/specs/07-kata-microvm.md,
// section 5.2.6).
func TestNetworkTestProven(t *testing.T) {
	m := New("1")
	result := map[string]bool{"": true, "kata-sandbox": false}
	m.SetNetworkTestProven(func() map[string]bool { return result })
	scrape := func() string {
		rec := httptest.NewRecorder()
		m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
		return rec.Body.String()
	}
	body := scrape()
	for _, want := range []string{
		`warren_network_test_proven{runtime_class=""} 1`,
		`warren_network_test_proven{runtime_class="kata-sandbox"} 0`,
	} {
		if !strings.Contains(body, want+"\n") {
			t.Errorf("the metrics have no line %q:\n%s", want, body)
		}
	}
	result = map[string]bool{"": false}
	body = scrape()
	if !strings.Contains(body, `warren_network_test_proven{runtime_class=""} 0`+"\n") || strings.Contains(body, "kata-sandbox") {
		t.Errorf("metrics after the class went out of the list:\n%s", body)
	}
	var none *Metrics
	none.SetNetworkTestProven(func() map[string]bool { return nil })
}

// The gauge warren_network_test_last_result_timestamp_seconds has one series
// for each class of the result of its function, at each scrape. The value is
// the Unix time.
func TestNetworkTestLastResult(t *testing.T) {
	m := New("1")
	result := map[string]time.Time{}
	m.SetNetworkTestLastResult(func() map[string]time.Time { return result })
	scrape := func() string {
		rec := httptest.NewRecorder()
		m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
		return rec.Body.String()
	}
	if body := scrape(); strings.Contains(body, "warren_network_test_last_result_timestamp_seconds{") {
		t.Errorf("a class with no result has a series:\n%s", body)
	}
	result = map[string]time.Time{"": time.Unix(1767225600, 5e8), "kata-sandbox": time.Unix(1767229200, 0)}
	body := scrape()
	for _, want := range []string{
		`warren_network_test_last_result_timestamp_seconds{runtime_class=""} 1.7672256e+09`,
		`warren_network_test_last_result_timestamp_seconds{runtime_class="kata-sandbox"} 1.7672292e+09`,
	} {
		if !strings.Contains(body, want+"\n") {
			t.Errorf("the metrics have no line %q:\n%s", want, body)
		}
	}
	var none *Metrics
	none.SetNetworkTestLastResult(func() map[string]time.Time { return nil })
}

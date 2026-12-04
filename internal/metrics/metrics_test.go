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

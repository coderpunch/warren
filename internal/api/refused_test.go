package api

import (
	"fmt"
	"strings"
	"testing"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/template"
)

// The start and the restart of a blocked template get the status 409 with
// the management text: the user text, one space, and the text of the
// violation with the field (docs/specs/06-writable-templates.md, section
// 7.5). The stop stays possible.
func TestStartOfABlockedTemplate(t *testing.T) {
	source, _, run := templateSource(t)
	run()
	h := sourceHandler(source)
	entry, ok := source.Entry(idBlocked)
	if !ok || entry.Policy.Blocked == "" {
		t.Fatalf("the test is wrong: the template is not blocked: %+v", entry)
	}
	inst := h.Instances.(*fakeInstances)
	// The manager returns the error of a blocked template also when the
	// pod operates. The handler can get it in a second wrap.
	inst.err = fmt.Errorf("start sandbox: %w", &backend.RulesError{Violation: entry.Policy.Blocked})
	want := template.TextBlocked + " " + entry.Policy.Blocked
	if !strings.HasPrefix(entry.Policy.Blocked, "memory_limit: ") {
		t.Fatalf("the test is wrong: violation %q", entry.Policy.Blocked)
	}
	for _, op := range []string{"start", "restart"} {
		rec, out := do(h, "POST", base+idBlocked+"/"+op, `{"user_id": "alice"}`)
		if rec.Code != 409 || out["detail"] != want {
			t.Errorf("%s: %d %v, want 409 with %q", op, rec.Code, out, want)
		}
		if len(want) > 256 {
			t.Errorf("the text has %d bytes, more than 256", len(want))
		}
	}
	if inst.waited {
		t.Error("the handler waited for a sandbox that cannot start")
	}
	inst.err = nil
	if rec, _ := do(h, "POST", base+idBlocked+"/stop", `{"user_id": "alice"}`); rec.Code != 200 {
		t.Errorf("stop of a blocked template: %d, want 200", rec.Code)
	}
	if got := strings.Join(inst.calls, ","); got != "start,restart,stop" {
		t.Errorf("calls = %s", got)
	}
}

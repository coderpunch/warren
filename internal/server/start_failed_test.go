package server_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/gorilla/websocket"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/metrics"
	"github.com/coderpunch/warren/internal/proxy"
	"github.com/coderpunch/warren/internal/scope"
)

// backend.ErrStartFailed: an HTTP request gets the status 502 with the
// text of docs/specs/07-kata-microvm.md, section 5.3, and the metric of
// the proxy errors gets the kind backend. A WebSocket gets the close code
// 1011 with the same text.
func TestStartFailedReplies(t *testing.T) {
	m := metrics.New("test")
	e := newEnvWith(t, func(o *proxy.Options) { o.Metrics = m })
	name := scope.Ref{TemplateID: "personal", Kind: scope.KindUser, Value: "carol"}.Name()
	e.resolver.mu.Lock()
	e.resolver.errors = map[string]error{name: fmt.Errorf("wrapped: %w", backend.ErrStartFailed)}
	e.resolver.mu.Unlock()

	resp := e.request("GET", "/files/cwd", "carol", nil)
	b := body(t, resp)
	if resp.StatusCode != http.StatusBadGateway || detailOf(t, b) != proxy.TextStartFailed ||
		proxy.TextStartFailed != "The terminal cannot start. Tell an administrator." {
		t.Errorf("status = %d, body = %s", resp.StatusCode, b)
	}
	if text := metricsOf(m); !strings.Contains(text, `warren_proxy_errors_total{kind="backend"} 1`) {
		t.Errorf("metrics:\n%s", text)
	}
	conn, _, err := e.dial("/events", "carol", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"auth","token":"`+connectionKey+`"}`)); err != nil {
		t.Fatal(err)
	}
	if code, text := closeOf(t, conn); code != websocket.CloseInternalServerErr || text != proxy.TextStartFailed {
		t.Errorf("close = %d %q, want 1011 with the text", code, text)
	}
}

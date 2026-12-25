package proxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/coderpunch/warren/internal/backend"
)

// The tests of the relay are in internal/server. This file has only the
// tests that must control the order of the events in session.finish.

// stoppedLease is a lease whose Done is closed.
type stoppedLease struct {
	done  chan struct{}
	cause string
	mu    sync.Mutex
	// notifiedAt is the time of the first call of Notified.
	notifiedAt time.Time
}

func (l *stoppedLease) Target() backend.Target { return backend.Target{} }
func (l *stoppedLease) Release()               {}
func (l *stoppedLease) Done() <-chan struct{}  { return l.done }
func (l *stoppedLease) Cause() string          { return l.cause }

func (l *stoppedLease) Notified() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.notifiedAt.IsZero() {
		l.notifiedAt = time.Now()
	}
}

func (l *stoppedLease) notified() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.notifiedAt
}

// wsServer is the server of wsPair.
func wsServer(t *testing.T) (*httptest.Server, <-chan *websocket.Conn) {
	accepted := make(chan *websocket.Conn, 1)
	upgrader := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		accepted <- conn
	}))
	t.Cleanup(srv.Close)
	return srv, accepted
}

// wsPair returns the two ends of one WebSocket: the end of the server, as
// warren has it, and the end of the peer.
func wsPair(t *testing.T, srv *httptest.Server, accepted <-chan *websocket.Conn) (warren, peer *websocket.Conn) {
	t.Helper()
	peer, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { peer.Close() })
	select {
	case warren = <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("no WebSocket at the server")
	}
	t.Cleanup(func() { warren.Close() })
	return warren, peer
}

// readClose reads until the close message, and returns its code and text.
// It returns the time at which the close message came.
func readClose(conn *websocket.Conn) (int, string, time.Time) {
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		_, _, err := conn.ReadMessage()
		if err == nil {
			continue
		}
		at := time.Now()
		if ce, ok := err.(*websocket.CloseError); ok {
			return ce.Code, ce.Text, at
		}
		return 0, err.Error(), at
	}
}

// The sandbox side of a relay stops first, with a close code of its own,
// while Done is closed. The client gets the code 1012 and the text of the
// cause, and not the code of the sandbox. Notified comes before the close
// message to the sandbox.
//
// When finish starts, the event of the sandbox and Done are both ready. Go
// selects one of the two at random. Thus the loop runs the two paths: the
// path of Done, and the path of a sandbox that stops first, in which finish
// examines Done before it selects the code for the client.
func TestFinishWhenTheSandboxStopsWhileDoneIsClosed(t *testing.T) {
	const cause = "The terminal restarts: maximum lifetime"
	srv, accepted := wsServer(t)

	for i := 0; i < 64; i++ {
		client, clientPeer := wsPair(t, srv, accepted)
		sandbox, sandboxPeer := wsPair(t, srv, accepted)
		lease := &stoppedLease{done: make(chan struct{}), cause: cause}
		close(lease.done)
		s := &session{proxy: &Proxy{closing: make(chan struct{})}, client: client, sandbox: sandbox, lease: lease}

		// The copy loop from the sandbox stopped with the code 4004.
		sandboxDone := make(chan closeInfo, 1)
		sandboxDone <- closeInfo{side: sideSandbox, code: 4004, text: "gone"}
		// The client pump reads until the reply to the close message.
		clientDone := make(chan closeInfo, 1)
		go func() {
			for {
				if _, _, err := client.NextReader(); err != nil {
					clientDone <- readFailure(sideClient, err)
					return
				}
			}
		}()
		type closed struct {
			code int
			text string
			at   time.Time
		}
		atSandbox := make(chan closed, 1)
		go func() {
			code, text, at := readClose(sandboxPeer)
			atSandbox <- closed{code, text, at}
		}()
		result := make(chan string, 1)
		go func() { result <- s.finish(clientDone, sandboxDone) }()

		code, text, _ := readClose(clientPeer)
		if code != websocket.CloseServiceRestart || text != cause {
			t.Fatalf("run %d: close at the client = %d %q, want 1012 %q", i, code, text, cause)
		}
		var audit string
		select {
		case audit = <-result:
		case <-time.After(10 * time.Second):
			t.Fatalf("run %d: finish did not return", i)
		}
		if audit != stoppedPrefix+cause {
			t.Errorf("run %d: audit text = %q, want %q", i, audit, stoppedPrefix+cause)
		}
		sb := <-atSandbox
		at := lease.notified()
		if sb.code != websocket.CloseGoingAway {
			t.Errorf("run %d: close at the sandbox = %d %q, want 1001", i, sb.code, sb.text)
		}
		if at.IsZero() || at.After(sb.at) {
			t.Errorf("run %d: Notified at %v, close message at the sandbox at %v; want Notified first", i, at, sb.at)
		}
	}
}

// The sandbox closes with the code 1000, and a write of the client pump to
// the sandbox fails because of that. The client continues to send input, and
// it reads the output slowly. It gets all the output and the code 1000.
//
// The two events are both ready when finish starts. Go selects one of the
// two at random. Thus the loop runs the two paths.
func TestFinishReadsTheClientAfterAFailedWriteToTheSandbox(t *testing.T) {
	const messages = 100
	srv, accepted := wsServer(t)
	for i := 0; i < 16; i++ {
		client, clientPeer := wsPair(t, srv, accepted)
		sandbox, sandboxPeer := wsPair(t, srv, accepted)
		s := &session{proxy: &Proxy{closing: make(chan struct{})}, client: client, sandbox: sandbox,
			lease: &stoppedLease{done: make(chan struct{})}}
		go func() { _, _, _ = readClose(sandboxPeer) }()

		// The input of the client. It stops when the client answers the
		// close message.
		chunk := make([]byte, 4<<10)
		go func() {
			for clientPeer.WriteMessage(websocket.BinaryMessage, chunk) == nil {
			}
		}()
		type result struct {
			messages int
			err      error
		}
		atClient := make(chan result, 1)
		go func() {
			_ = clientPeer.SetReadDeadline(time.Now().Add(10 * time.Second))
			for n := 0; ; n++ {
				if _, _, err := clientPeer.ReadMessage(); err != nil {
					atClient <- result{n, err}
					return
				}
				time.Sleep(time.Millisecond)
			}
		}()
		for n := 0; n < messages; n++ {
			if err := client.WriteMessage(websocket.BinaryMessage, make([]byte, 4<<10)); err != nil {
				t.Fatal(err)
			}
		}

		sandboxDone := make(chan closeInfo, 1)
		sandboxDone <- closeInfo{side: sideSandbox, code: websocket.CloseNormalClosure}
		clientDone := make(chan closeInfo, 1)
		clientDone <- closeInfo{side: sideSandbox, code: websocket.CloseAbnormalClosure, writeFailed: true}
		if audit := s.finish(clientDone, sandboxDone); audit != "closed by sandbox, code 1000" {
			t.Errorf("run %d: audit text = %q", i, audit)
		}
		// ServeWS closes the connections after finish.
		client.Close()
		sandbox.Close()
		got := <-atClient
		if got.messages != messages || !websocket.IsCloseError(got.err, websocket.CloseNormalClosure) {
			t.Errorf("run %d: the client got %d of %d messages, then %v; want all messages and the code 1000",
				i, got.messages, messages, got.err)
		}
	}
}

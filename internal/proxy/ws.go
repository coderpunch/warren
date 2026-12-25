package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/httpx"
	"github.com/coderpunch/warren/internal/scope"
	"github.com/coderpunch/warren/internal/template"
)

// wsAuth is the method by which a WebSocket route gets its credential.
type wsAuth int

const (
	wsUnknown wsAuth = iota
	// wsFirstMessage: the first text message is a JSON object with
	// type "auth" and the key in "token"
	// (docs/open-terminal-api.md, section 4.3).
	wsFirstMessage
	// wsHeader: the upgrade request has the key in the Authorization
	// header. The browser view routes use this method
	// (docs/protocol.md, section 4.2.2).
	wsHeader
)

var (
	firstMessageRoutes = regexp.MustCompile(
		`^/(events|execute|execute/[^/]+/status|api/terminals/[^/]+|desktop/stream|desktop/audio|agents/sessions/[^/]+/connect)$`)
	headerRoutes = regexp.MustCompile(`^/browser/view/[^/]+/[^/]+/(ws|stream|vnc)$`)
)

func classifyWS(path string) wsAuth {
	switch {
	case firstMessageRoutes.MatchString(path):
		return wsFirstMessage
	case headerRoutes.MatchString(path):
		return wsHeader
	}
	return wsUnknown
}

// Close codes that warren sends. Open WebUI and its browser client give
// these codes a meaning (docs/protocol.md, section 4.2).
const (
	closeBad       = 4000
	closeAuth      = 4001
	closeForbidden = 4003
	closeNotFound  = 4004
)

// restartText is the text of the close with the code 1012 when warren
// stops (docs/specs/01-end-to-end-test.md, case E24, and open item O16).
// Cases E24, E62 and E86 of the end-to-end test use the same text
// (test/e2e/openwebui.py, RESTART_TEXT).
const restartText = "The server restarts"

const (
	maxAuthMessageBytes = 64 << 10
	maxHandshakeBytes   = 64 << 10
	handshakeTimeout    = 15 * time.Second
	// wsStartTimeout is the maximum time that a WebSocket waits for its
	// sandbox.
	wsStartTimeout = 50 * time.Second
	// closeWait is the maximum time that warren waits for the reply to a
	// close message.
	closeWait = 3 * time.Second
	// stopWait is the maximum time that warren waits for Done of a lease
	// when the connection to the sandbox stops with no close code. The stop
	// of a pod usually breaks the connection a short time before the pod
	// cache shows the stop.
	stopWait = time.Second
	// stoppedPrefix starts the audit text of a connection that got the
	// notice of a stop.
	stoppedPrefix = "sandbox stopped: "
)

var upgrader = websocket.Upgrader{
	HandshakeTimeout: 10 * time.Second,
	ReadBufferSize:   32 << 10,
	WriteBufferSize:  32 << 10,
	// Only the Open WebUI backend calls warren. A backend sends no Origin
	// header. A request with an Origin header comes from a browser, and
	// warren refuses it.
	CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == "" },
	Error: func(w http.ResponseWriter, _ *http.Request, status int, _ error) {
		httpx.Error(w, status, "WebSocket handshake failed")
	},
}

// ServeWS handles a WebSocket upgrade request. It does the authentication
// itself, because six routes have their credential in the first message and
// not in a header.
//
// ServeWS calls finished one time before it returns. Shutdown waits until
// that call is complete. Thus the caller can write its audit record there,
// and the record is not lost when warren stops.
func (p *Proxy) ServeWS(w http.ResponseWriter, r *http.Request, finished func()) {
	if finished == nil {
		finished = func() {}
	}
	counted := false
	defer func() {
		finished()
		if counted {
			p.sockets.Done()
		}
	}()

	info := httpx.InfoFrom(r.Context())
	info.WebSocket = true

	kind := classifyWS(r.URL.Path)
	if kind == wsUnknown {
		info.Detail = "no WebSocket route"
		httpx.Error(w, http.StatusNotFound, "Not found")
		return
	}
	if err := validatePath(r.URL.Path); err != nil {
		info.Detail = "invalid path"
		httpx.Error(w, http.StatusBadRequest, "Invalid path")
		return
	}
	id, sessionID, rerr := readIdentity(r.Header)
	if rerr != nil {
		info.Detail = rerr.detail
		httpx.Error(w, rerr.status, rerr.detail)
		return
	}

	// A request that has an Authorization header must have a correct key.
	headerAuth := false
	if _, present := r.Header["Authorization"]; present {
		if !p.opts.Keys.RequestAuthorized(r) {
			info.Detail = "bad key in header"
			unauthorized(w)
			return
		}
		headerAuth = true
	}
	if kind == wsHeader && !headerAuth {
		info.Detail = "no key in header"
		unauthorized(w)
		return
	}

	// Warren must accept a WebSocket before it can read the key from the
	// first message. A limit on the number of such sockets prevents a
	// client with no key from the use of all memory.
	preAuth := !headerAuth
	if preAuth {
		select {
		case p.preAuth <- struct{}{}:
		default:
			info.Detail = "too many WebSockets wait for authentication"
			w.Header().Set("Retry-After", "1")
			httpx.Error(w, http.StatusServiceUnavailable, "Too many connections")
			return
		}
	}
	releasePreAuth := func() {
		if preAuth {
			<-p.preAuth
			preAuth = false
		}
	}
	defer releasePreAuth()

	// Count the socket before the upgrade. Shutdown waits for all sockets.
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		info.Detail = "warren stops"
		w.Header().Set("Retry-After", "5")
		httpx.Error(w, http.StatusServiceUnavailable, restartText)
		return
	}
	p.sockets.Add(1)
	counted = true
	p.mu.Unlock()

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		info.Detail = "upgrade: " + truncate(err.Error(), maxErrorText)
		return
	}
	defer conn.Close()

	var firstMessage map[string]json.RawMessage
	if kind == wsFirstMessage {
		var ok bool
		firstMessage, ok = p.readAuthMessage(conn, headerAuth)
		if !ok {
			info.Detail = "first message authentication failed"
			closeAndWait(conn, closeAuth, "Invalid API key")
			return
		}
	}
	releasePreAuth()
	conn.SetReadLimit(p.opts.MaxMessageBytes)

	// The caller is authenticated from this point.
	rt, rerr := p.resolveRoute(id, sessionID)
	if rerr != nil {
		info.Detail = rerr.detail
		if rerr.kind != "" {
			p.opts.Metrics.ProxyError(rerr.kind)
		}
		closeAndWait(conn, rerr.close, rerr.detail)
		return
	}
	fillInfo(r.Context(), rt)
	p.opts.Metrics.WebSocketOpened()
	defer p.opts.Metrics.WebSocketClosed()
	p.opts.Logger.Info("websocket open", "log", "audit", "request_id", info.RequestID,
		"path", httpx.RedactPath(r.URL.Path), "user", info.UserID, "template", info.Template,
		"context", info.Context, "sandbox", info.Sandbox)

	// After the upgrade, the HTTP server does not monitor the connection.
	// The context ends when the client goes away, when warren stops, or
	// when the wait for the sandbox is too long.
	ctx, cancel := context.WithTimeout(r.Context(), wsStartTimeout)
	defer cancel()
	go func() {
		select {
		case <-p.closing:
			cancel()
		case <-ctx.Done():
		}
	}()

	s := &session{proxy: p, client: conn}
	// From this point only the client pump reads from the client. It finds
	// a client that goes away, and it answers pings, while the sandbox
	// starts.
	sandboxReady := make(chan *websocket.Conn, 1)
	clientDone := make(chan closeInfo, 1)
	// clientGone is true after the client went away before the relay.
	var clientGone atomic.Bool
	go func() {
		clientDone <- s.pumpClient(sandboxReady, func() {
			clientGone.Store(true)
			cancel()
		})
	}()
	// left ends the handler of a client that went away. This is not a
	// failure of warren or of the sandbox, thus no metric counts it.
	left := func() {
		info.Detail = "client went away"
		sandboxReady <- nil
		<-clientDone
	}

	// refuseThen stops a connection that has no sandbox connection. It calls
	// sent, if not nil, after the write of the close message, and before the
	// wait for the reply of the client.
	refuseThen := func(code int, text, detail string, sent func()) {
		sandboxReady <- nil
		info.Detail = detail
		closeConn(conn, code, text)
		if sent != nil {
			sent()
		}
		_ = conn.NetConn().SetReadDeadline(time.Now().Add(closeWait))
		<-clientDone
	}
	refuse := func(code int, text, detail string) { refuseThen(code, text, detail, nil) }

	lease, err := p.opts.Backend.Acquire(ctx, backend.Request{Ref: rt.ref, UserID: rt.id.UserID, WebSocket: true})
	if err != nil {
		switch {
		case clientGone.Load():
			left()
		case errors.Is(err, backend.ErrCapacity):
			p.opts.Metrics.ProxyError("limit")
			refuse(websocket.CloseTryAgainLater, "The server has no capacity for a new terminal", "sandbox capacity")
		case errors.Is(err, backend.ErrLimit):
			p.opts.Metrics.ProxyError("limit")
			refuse(closeForbidden, "You have too many terminals", "sandbox limit")
		case errors.Is(err, backend.ErrVolumeLimit):
			p.opts.Metrics.ProxyError("limit")
			refuse(closeForbidden, "You have too many terminals with saved files", "volume limit")
		case errors.Is(err, backend.ErrTemplateRules):
			// The code 4003 stops the browser client: a second attempt
			// does not help (docs/specs/06-writable-templates.md, section
			// 7.5).
			p.opts.Metrics.ProxyError("rules")
			refuse(closeForbidden, template.TextBlocked, rulesDetail(err))
		case errors.Is(err, backend.ErrStartFailed):
			// The browser client tries again after code 1011. Each attempt
			// in the wait gets the same reply, and warren makes no pod
			// (docs/specs/07-kata-microvm.md, section 5.3).
			p.opts.Metrics.ProxyError("backend")
			refuse(websocket.CloseInternalServerErr, TextStartFailed, "sandbox start failed")
		case errors.Is(err, backend.ErrNotReady), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
			// The browser client tries again after code 1013.
			p.opts.Metrics.ProxyError("not_ready")
			refuse(websocket.CloseTryAgainLater, "The terminal is not ready", "sandbox not ready")
		default:
			p.opts.Metrics.ProxyError("backend")
			refuse(websocket.CloseInternalServerErr, "The terminal is not available",
				"acquire: "+truncate(err.Error(), maxErrorText))
		}
		return
	}
	defer lease.Release()
	target := lease.Target()
	s.lease = lease
	// From here, the handler acts on Done of the lease. The handshake with
	// the sandbox stops on Done: the sandbox controls its time.
	go func() {
		select {
		case <-lease.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	// refuseStopped gives the notice of the stop to a client that has no
	// relay. Notified comes immediately after the write of the close
	// message.
	refuseStopped := func() {
		p.opts.Metrics.ProxyError("stopped")
		cause := lease.Cause()
		refuseThen(websocket.CloseServiceRestart, cause, stoppedPrefix+truncate(cause, maxErrorText), lease.Notified)
	}

	up, status, code, err := p.dialSandbox(ctx, r, rt, target)
	if err != nil {
		// With no HTTP status from the sandbox, the cause can be the stop
		// of the pod. A status of the sandbox keeps its code while Done is
		// open. A client that went away also ends the handshake: then do
		// not wait for Done.
		gone := clientGone.Load()
		if stopped(lease.Done(), status == 0 && !gone) {
			refuseStopped()
			return
		}
		if gone {
			left()
			return
		}
		p.opts.Metrics.ProxyError("upstream")
		refuse(code, "The terminal refused the connection", "dial sandbox: "+truncate(err.Error(), maxErrorText))
		return
	}
	defer up.Close()
	up.SetReadLimit(p.opts.MaxMessageBytes)
	s.sandbox = up

	if firstMessage != nil {
		// Put the private key of the sandbox in place of the connection key.
		token, _ := json.Marshal(target.APIKey)
		firstMessage["token"] = token
		data, _ := json.Marshal(firstMessage)
		_ = up.SetWriteDeadline(time.Now().Add(p.opts.WriteTimeout))
		if err := up.WriteMessage(websocket.TextMessage, data); err != nil {
			if stopped(lease.Done(), true) {
				refuseStopped()
				return
			}
			refuse(websocket.CloseInternalServerErr, "The terminal is not available",
				"send first message: "+truncate(err.Error(), maxErrorText))
			return
		}
	}
	sandboxReady <- up
	sandboxDone := make(chan closeInfo, 1)
	go func() { sandboxDone <- s.copyMessages(conn, up, false, 0, nil) }()

	info.Detail = s.finish(clientDone, sandboxDone)
}

// stopped reports whether done is closed. With wait, it waits a maximum of
// stopWait for done.
func stopped(done <-chan struct{}, wait bool) bool {
	select {
	case <-done:
		return true
	default:
	}
	if !wait {
		return false
	}
	timer := time.NewTimer(stopWait)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	httpx.Error(w, http.StatusUnauthorized, "Invalid API key")
}

// readAuthMessage reads the first message of a client. It returns the JSON
// object and true if the message is an "auth" message and the caller has a
// correct key.
func (p *Proxy) readAuthMessage(conn *websocket.Conn, headerAuth bool) (map[string]json.RawMessage, bool) {
	conn.SetReadLimit(maxAuthMessageBytes)
	_ = conn.SetReadDeadline(time.Now().Add(p.opts.AuthTimeout))
	defer conn.SetReadDeadline(time.Time{})

	mt, data, err := conn.ReadMessage()
	if err != nil || mt != websocket.TextMessage {
		return nil, false
	}
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(data, &msg); err != nil || msg == nil {
		return nil, false
	}
	var typ string
	if err := json.Unmarshal(msg["type"], &typ); err != nil || typ != "auth" {
		return nil, false
	}
	if headerAuth {
		return msg, true
	}
	var token string
	if err := json.Unmarshal(msg["token"], &token); err != nil {
		return nil, false
	}
	return msg, p.opts.Keys.Match(token)
}

// budgetConn stops a read when the peer sent more bytes than the budget.
// The WebSocket library reads the handshake reply with no size limit. A
// hostile sandbox can send a reply that has no end.
type budgetConn struct {
	net.Conn
	// left is the number of bytes that the peer can send. A negative
	// value means no limit.
	left atomic.Int64
}

var errHandshakeTooLarge = errors.New("the handshake reply of the sandbox is too large")

func (c *budgetConn) Read(p []byte) (int, error) {
	left := c.left.Load()
	if left < 0 {
		return c.Conn.Read(p)
	}
	if left == 0 {
		return 0, errHandshakeTooLarge
	}
	if int64(len(p)) > left {
		p = p[:left]
	}
	n, err := c.Conn.Read(p)
	c.left.Add(-int64(n))
	return n, err
}

// dialSandbox opens the WebSocket to the sandbox. On a failure it returns
// the HTTP status of the sandbox, or 0 if the sandbox sent no status, and the
// close code for the client.
func (p *Proxy) dialSandbox(ctx context.Context, r *http.Request, rt route, target backend.Target) (*websocket.Conn, int, int, error) {
	u := *target.URL
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	default:
		u.Scheme = "ws"
	}
	u.Path = r.URL.Path
	u.RawPath = r.URL.RawPath
	u.RawQuery = filterQuery(r.URL.Path, r.URL.RawQuery)

	// The sandbox reads its credential from the first message or from the
	// path token, and not from a header. Thus warren sends only the two
	// owner headers.
	h := http.Header{}
	h.Set(scope.HeaderUserID, rt.id.UserID)
	if rt.sessionID != "" {
		h.Set(scope.HeaderSessionID, rt.sessionID)
	}

	var limited *budgetConn
	// stopWatch ends the watch of the context. The library stops the
	// handshake only at the deadline of the context, not at its end. Thus
	// the watch closes the connection when the context ends: the sandbox
	// controls the time of its reply, and Done of the lease ends the
	// context.
	var stopWatch func() bool
	dialer := websocket.Dialer{
		Proxy: nil,
		NetDialContext: func(dialCtx context.Context, network, addr string) (net.Conn, error) {
			conn, err := p.dial(dialCtx, network, addr)
			if err != nil {
				return nil, err
			}
			limited = &budgetConn{Conn: conn}
			limited.left.Store(maxHandshakeBytes)
			// The library ends its own context when the handshake ends.
			// Watch the context of the caller.
			stopWatch = context.AfterFunc(ctx, func() { _ = conn.Close() })
			return limited, nil
		},
		HandshakeTimeout: handshakeTimeout,
		ReadBufferSize:   32 << 10,
		WriteBufferSize:  32 << 10,
	}
	up, resp, err := dialer.DialContext(ctx, u.String(), h)
	if stopWatch != nil && !stopWatch() && err == nil {
		// The context ended at the end of the handshake, and the watch
		// closed the connection.
		return nil, 0, websocket.CloseInternalServerErr, ctx.Err()
	}
	if err != nil {
		code, status := websocket.CloseInternalServerErr, 0
		if resp != nil {
			status = resp.StatusCode
			switch resp.StatusCode {
			case http.StatusUnauthorized:
				code = closeAuth
			case http.StatusForbidden, http.StatusNotFound:
				// Open Terminal refuses an unknown session or a bad path
				// token with status 403 before it accepts the WebSocket
				// (docs/open-terminal-api.md, section 4.3).
				code = closeNotFound
			}
		}
		return nil, status, code, err
	}
	// Warren offers no extension and no subprotocol. The library accepts
	// compression that a server selects with no offer, and the size limit
	// then counts only compressed bytes.
	if resp.Header.Get("Sec-WebSocket-Extensions") != "" || resp.Header.Get("Sec-WebSocket-Protocol") != "" {
		_ = up.Close()
		return nil, resp.StatusCode, websocket.CloseInternalServerErr,
			errors.New("the sandbox selected an extension or a subprotocol that warren did not offer")
	}
	limited.left.Store(-1)
	return up, resp.StatusCode, 0, nil
}

// side is one end of a relay.
type side int

const (
	sideClient side = iota
	sideSandbox
	sideWarren
)

func (s side) String() string {
	switch s {
	case sideClient:
		return "client"
	case sideSandbox:
		return "sandbox"
	}
	return "warren"
}

// closeInfo describes why one direction of a relay stopped.
type closeInfo struct {
	// side is the end that stopped.
	side side
	code int
	text string
	// writeFailed: a write to this side failed. The reader of this side
	// can have the real close code.
	writeFailed bool
}

// session is one WebSocket relay.
type session struct {
	proxy   *Proxy
	client  *websocket.Conn
	sandbox *websocket.Conn
	// lease is the lease on the sandbox. On its Done, the relay gives the
	// notice of the stop to the client.
	lease backend.Lease
	// closing is true after warren sent a close message. The copy loops
	// then read and discard, until the reply to the close message comes.
	closing atomic.Bool
}

// pumpClient reads the client. Before the sandbox connection exists, it
// only waits for the first message: thus it sees a client that goes away,
// and the library answers pings. When the sandbox connection is ready, it
// copies messages to the sandbox.
func (s *session) pumpClient(sandboxReady <-chan *websocket.Conn, clientGone func()) closeInfo {
	mt, reader, err := s.client.NextReader()
	if err != nil {
		clientGone()
		<-sandboxReady
		return readFailure(sideClient, err)
	}
	up := <-sandboxReady
	if up == nil {
		// No sandbox. Read until the client answers the close message.
		for {
			if _, _, err := s.client.NextReader(); err != nil {
				return readFailure(sideClient, err)
			}
		}
	}
	return s.copyMessages(up, s.client, true, mt, reader)
}

func otherSide(fromClient bool) (src, dst side) {
	if fromClient {
		return sideClient, sideSandbox
	}
	return sideSandbox, sideClient
}

func readFailure(src side, err error) closeInfo {
	info := closeInfo{side: src, code: websocket.CloseAbnormalClosure}
	var ce *websocket.CloseError
	switch {
	case errors.As(err, &ce):
		info.code, info.text = ce.Code, ce.Text
	case errors.Is(err, websocket.ErrReadLimit):
		info.code, info.text = websocket.CloseMessageTooBig, "Message too large"
	}
	return info
}

// copyMessages copies each message from src to dst as a stream. It does not
// keep a message in memory, and it does not group messages: Open Terminal
// closes a terminal when too much input waits
// (docs/open-terminal-api.md, section 3.4). If reader is not nil, it is a
// message of src that the caller started to read.
func (s *session) copyMessages(dst, src *websocket.Conn, fromClient bool, mt int, reader io.Reader) closeInfo {
	srcSide, dstSide := otherSide(fromClient)
	writeFailure := closeInfo{side: dstSide, code: websocket.CloseAbnormalClosure, writeFailed: true}
	timeout := s.proxy.opts.WriteTimeout
	buf := make([]byte, 32<<10)
	for {
		if reader == nil {
			var err error
			mt, reader, err = src.NextReader()
			if err != nil {
				return readFailure(srcSide, err)
			}
		}
		if s.closing.Load() {
			if _, err := io.Copy(io.Discard, reader); err != nil {
				return readFailure(srcSide, err)
			}
			reader = nil
			continue
		}
		// Each write has a time limit. If not, a peer that stops reading
		// holds the relay, and nothing sees that the other peer went away.
		_ = dst.SetWriteDeadline(time.Now().Add(timeout))
		writer, err := dst.NextWriter(mt)
		if err != nil {
			return writeFailure
		}
		for {
			n, rerr := reader.Read(buf)
			if n > 0 {
				_ = dst.SetWriteDeadline(time.Now().Add(timeout))
				if _, werr := writer.Write(buf[:n]); werr != nil {
					return writeFailure
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				// Do not close the writer. A close sends the last frame,
				// and the part would arrive as a complete message.
				return readFailure(srcSide, rerr)
			}
		}
		if err := writer.Close(); err != nil {
			return writeFailure
		}
		reader = nil
	}
}

// finish waits until one side of a relay stops, or until Done of the lease
// closes. It then sends the close code to the other side, waits for the
// reply, and closes the connections. It returns a text for the audit record.
//
// On Done, the client gets the code 1012 and the text of the cause, and the
// sandbox gets the code 1001. The relay calls Notified immediately after the
// write to the client. Thus a sandbox that does not answer the close message
// cannot delay the stop of its pod.
func (s *session) finish(clientDone, sandboxDone <-chan closeInfo) string {
	var first closeInfo
	clientRunning, sandboxRunning := true, true
	// clientEnd gets a value when nothing reads the client any more. After a
	// failed write to the sandbox, the client pump stops, but the client can
	// continue to send. If a connection closes with input that nothing read,
	// Linux discards the output that waits, and the close message with it.
	// Thus read and discard until the client answers the close message.
	clientEnd := clientDone
	pumpStopped := func(info closeInfo) {
		if !info.writeFailed {
			clientRunning = false
			return
		}
		drained := make(chan closeInfo, 1)
		clientEnd = drained
		go func() {
			for {
				if _, _, err := s.client.NextReader(); err != nil {
					drained <- readFailure(sideClient, err)
					return
				}
			}
		}()
	}
	take := func(info closeInfo, fromClientPump bool) {
		first = info
		if fromClientPump {
			pumpStopped(info)
		} else {
			sandboxRunning = false
		}
	}
	done := s.lease.Done()
	stop := false
	select {
	case info := <-clientDone:
		take(info, true)
	case info := <-sandboxDone:
		take(info, false)
	case <-s.proxy.closing:
		first = closeInfo{side: sideWarren}
	case <-done:
		stop = true
	}

	// The two waits below use one timer. Together they are not longer than
	// stopWait.
	timer := time.NewTimer(stopWait)
	defer timer.Stop()
	expired := false

	// A failed write says only that a side is gone. The reader of that
	// side gets the close code. Wait a short time for it. If the sandbox
	// side is gone, Done can give the cause.
	if first.writeFailed {
		var doneWait <-chan struct{}
		if first.side == sideSandbox {
			doneWait = done
		}
		select {
		case info := <-clientDone:
			pumpStopped(info)
			if !info.writeFailed {
				first = info
			}
		case info := <-sandboxDone:
			sandboxRunning = false
			if !info.writeFailed {
				first = info
			}
		case <-doneWait:
			stop = true
		case <-timer.C:
			expired = true
		}
	}

	// The sandbox side stopped first. If the backend stops the sandbox,
	// the client gets the cause and not the code of the sandbox. With no
	// close code of the sandbox, wait a short time for Done: the stop of a
	// pod breaks the connection before the pod cache shows the stop.
	if !stop && first.side == sideSandbox {
		select {
		case <-done:
			stop = true
		default:
			if reserved(first.code) && !expired {
				select {
				case <-done:
					stop = true
				case <-timer.C:
				}
			}
		}
	}

	s.closing.Store(true)
	var cause string
	switch {
	case stop:
		cause = s.lease.Cause()
		closeConn(s.client, websocket.CloseServiceRestart, cause)
		// The write returned, with a success or with a failure.
		s.lease.Notified()
		closeConn(s.sandbox, websocket.CloseGoingAway, "")
	case first.side == sideClient:
		closeConn(s.sandbox, clientCloseCode(first.code), first.text)
	case first.side == sideSandbox:
		closeConn(s.client, sandboxCloseCode(first.code), first.text)
	default:
		closeConn(s.client, websocket.CloseServiceRestart, restartText)
		closeConn(s.sandbox, websocket.CloseGoingAway, "")
	}

	// Wait for the reply to the close message. A client loses the close
	// code if the connection closes immediately after the message.
	deadline := time.Now().Add(closeWait)
	_ = s.client.NetConn().SetReadDeadline(deadline)
	_ = s.sandbox.NetConn().SetReadDeadline(deadline)
	closeTimer := time.NewTimer(closeWait + time.Second)
	defer closeTimer.Stop()
	for clientRunning || sandboxRunning {
		select {
		case info := <-clientEnd:
			pumpStopped(info)
		case <-sandboxDone:
			sandboxRunning = false
		case <-closeTimer.C:
			// A copy loop can wait in a write. Stop it.
			_ = s.client.Close()
			_ = s.sandbox.Close()
			if clientRunning {
				<-clientEnd
			}
			if sandboxRunning {
				<-sandboxDone
			}
			clientRunning, sandboxRunning = false, false
		}
	}
	if stop {
		return stoppedPrefix + truncate(cause, maxErrorText)
	}
	return fmt.Sprintf("closed by %s, code %d", first.side, first.code)
}

// reserved reports whether a close code must not be in a close message.
func reserved(code int) bool {
	return code == websocket.CloseNoStatusReceived ||
		code == websocket.CloseAbnormalClosure ||
		code == websocket.CloseTLSHandshake ||
		code < 1000 || code > 4999
}

// sandboxCloseCode gives the code that the client gets when the sandbox
// side stops.
func sandboxCloseCode(code int) int {
	if reserved(code) {
		return websocket.CloseInternalServerErr
	}
	return code
}

// clientCloseCode gives the code that the sandbox gets when the client side
// stops.
func clientCloseCode(code int) int {
	if code == websocket.CloseNoStatusReceived {
		return websocket.CloseNormalClosure
	}
	if reserved(code) {
		return websocket.CloseGoingAway
	}
	return code
}

// closeConn sends a close message. The protocol permits a maximum of 123
// bytes of valid UTF-8 for the reason text.
func closeConn(conn *websocket.Conn, code int, text string) {
	if len(text) > 123 {
		text = text[:123]
	}
	for len(text) > 0 && !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	_ = conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(code, text), time.Now().Add(closeWait))
}

// closeAndWait sends a close message and reads until the peer answers, or
// until a time limit. Use it only when no other goroutine reads from conn.
func closeAndWait(conn *websocket.Conn, code int, text string) {
	closeConn(conn, code, text)
	_ = conn.SetReadDeadline(time.Now().Add(closeWait))
	for {
		if _, _, err := conn.NextReader(); err != nil {
			return
		}
	}
}

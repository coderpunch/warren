package proxy

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/httpx"
	"github.com/coderpunch/warren/internal/openapi"
	"github.com/coderpunch/warren/internal/scope"
)

// openAPIReads limits the number of sandbox documents that warren reads at
// the same time. A hostile sandbox can send a large document for each
// request, and warren must read it into memory.
var openAPIReads = make(chan struct{}, 4)

const (
	// The document of Open Terminal 0.18.1 has 40 KB.
	maxOpenAPIBytes = 256 << 10
	// openAPIStartWait is the time that the tool list waits for a sandbox.
	// Open WebUI stops the chat turn if the tool list does not come in 10
	// seconds (docs/protocol.md, section 9.4). Thus warren does not wait
	// for a sandbox that starts. It sends its complete tool list, and the
	// start continues.
	openAPIStartWait = 1500 * time.Millisecond
	// openAPIFetchTimeout is the maximum time to read the document of a
	// sandbox, with the wait for a place in openAPIReads.
	openAPIFetchTimeout = 2 * time.Second
)

// serveOpenAPI sends the tool list of warren. If the sandbox is ready, the
// list has only the tools that the sandbox also has. Warren never sends
// text from the document of a sandbox (refer to the package openapi).
func (p *Proxy) serveOpenAPI(w http.ResponseWriter, r *http.Request, rt route) {
	info := httpx.InfoFrom(r.Context())
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		httpx.Error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	body := p.opts.OpenAPI.Full()
	info.Detail = "complete tool list"

	ops, ok := p.sandboxOperations(r.Context(), rt)
	switch {
	case ok && p.opts.OpenAPI.Has(ops):
		// A document that leaves no tool is not valid. Warren then sends
		// its complete list.
		body = p.opts.OpenAPI.Filtered(ops)
		info.Detail = "tool list of the sandbox"
	case r.Context().Err() != nil:
		info.Detail = "client went away"
		w.WriteHeader(499)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}

// openAPILease gets a lease for the read of a document. It starts the sandbox
// if necessary.
func (p *Proxy) openAPILease(ctx context.Context, rt route) (backend.Lease, error) {
	ctx, cancel := context.WithTimeout(ctx, openAPIStartWait)
	defer cancel()
	return p.opts.Backend.Acquire(ctx, backend.Request{Ref: rt.ref, UserID: rt.id.UserID})
}

// sandboxOperations reads the operations that a sandbox has. The read stops
// when the backend decides to stop the sandbox, or when the sandbox has a new
// address.
func (p *Proxy) sandboxOperations(ctx context.Context, rt route) (openapi.Operations, bool) {
	lease, err := p.openAPILease(ctx, rt)
	if err != nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, openAPIFetchTimeout)
	defer cancel()
	select {
	case openAPIReads <- struct{}{}:
	default:
		// Too many reads at this time. The request waits with no lease: a
		// different sandbox can have the address at the end of the wait.
		lease.Release()
		select {
		case openAPIReads <- struct{}{}:
		case <-ctx.Done():
			// The complete list is a safe reply.
			return nil, false
		}
		if lease, err = p.openAPILease(ctx, rt); err != nil {
			<-openAPIReads
			return nil, false
		}
	}
	defer func() { <-openAPIReads }()
	defer lease.Release()
	go func() {
		select {
		case <-lease.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	target := lease.Target()
	u := *target.URL
	u.Path = "/openapi.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Authorization", "Bearer "+target.APIKey)
	req.Header.Set(scope.HeaderUserID, rt.id.UserID)
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxOpenAPIBytes+1))
	if err != nil || len(data) > maxOpenAPIBytes {
		return nil, false
	}
	return openapi.OperationsOf(data)
}

// Package backend gives the proxy access to sandboxes.
package backend

import (
	"context"
	"errors"
	"net/url"

	"github.com/coderpunch/warren/internal/scope"
)

// Target is one Open Terminal server that warren can call.
type Target struct {
	// URL is the base URL of the server, for example http://10.0.0.5:8000.
	URL *url.URL
	// APIKey is the private key of this server. Warren never sends it to
	// a client.
	APIKey string
}

// Request asks for the use of one sandbox.
type Request struct {
	// Ref identifies the sandbox.
	Ref scope.Ref
	// UserID is the user that Open WebUI gave for the request. For a shared
	// or model scope it is not part of Ref. A backend uses it for limits.
	UserID string
	// WebSocket is true for a connection that can stay open for a long time.
	WebSocket bool
}

// Lease is the permission to use a sandbox for one request or connection.
// While a lease is open, the backend must not stop the sandbox because it is
// idle. Before each other stop, the backend closes Done.
type Lease interface {
	Target() Target
	// Release ends the lease. The caller must call it one time. Release
	// also counts as Notified: a holder that ends has no client to tell.
	Release()
	// Done returns a channel that closes when the sandbox stops, or when the
	// backend decides to stop it. The holder of the lease must then end its
	// use of the sandbox.
	Done() <-chan struct{}
	// Cause returns a short text for the client. It is valid after Done
	// closes. It has no data of a user and no name of a Kubernetes object.
	Cause() string
	// Notified tells the backend that the holder gave the notice to its
	// client. The holder calls it one time, after Done closes.
	Notified()
}

// Errors that a backend can return. The proxy changes them into an HTTP
// status or a WebSocket close code.
var (
	// ErrNotReady means that the sandbox did not become ready in time. The
	// client can try again.
	ErrNotReady = errors.New("sandbox is not ready")
	// ErrLimit means that the user has the maximum number of sandboxes.
	ErrLimit = errors.New("sandbox limit of the user reached")
	// ErrVolumeLimit means that the user has the maximum number of volumes.
	// A new sandbox would need one more.
	ErrVolumeLimit = errors.New("volume limit of the user reached")
	// ErrCapacity means that warren has its maximum number of sandboxes.
	// The user cannot correct this.
	ErrCapacity = errors.New("no capacity for a new sandbox")
)

// Backend gives leases on sandboxes. An implementation can start a sandbox
// and wait until it is ready. The context of Acquire has the deadline for
// that wait.
type Backend interface {
	Acquire(ctx context.Context, req Request) (Lease, error)
}

// Static is a Backend that sends all sandboxes to one server. It gives no
// isolation. Use it only for development.
type Static struct {
	Server Target
}

type staticLease struct{ target Target }

// never is a channel that never closes. The development backend never stops
// its server.
var never = make(chan struct{})

func (l staticLease) Target() Target      { return l.target }
func (staticLease) Release()              {}
func (staticLease) Done() <-chan struct{} { return never }
func (staticLease) Cause() string         { return "" }
func (staticLease) Notified()             {}

// Acquire returns a lease on the one server.
func (s Static) Acquire(context.Context, Request) (Lease, error) {
	return staticLease{s.Server}, nil
}

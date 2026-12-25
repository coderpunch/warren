// Package api implements the management API that Open WebUI calls on an
// orchestrator connection (docs/protocol.md, section 4.6).
//
// A template is a file policy or a user template
// (docs/specs/06-writable-templates.md). The file policies come from the
// policy file, and they are read-only. Open WebUI makes, changes, and
// deletes the user templates with the write calls of this package.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/httpx"
	"github.com/coderpunch/warren/internal/kube"
	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/scope"
	"github.com/coderpunch/warren/internal/template"
)

// Prefix is the path prefix of the management API. Warren never sends a
// path with this prefix to a sandbox.
const Prefix = "/api/v1/"

const templatesPath = "/api/v1/terminals/templates"

// Policies gives the current policies. *template.Source implements it.
type Policies interface {
	Get(id string) (policy.Policy, bool)
	// List gives the file policies, the usable templates, and the
	// blocked templates, in the order of the IDs.
	List() []policy.Policy
	// Lookup gives the policy and the status of a template ID
	// (docs/specs/06-writable-templates.md, section 7.3). A file policy
	// is usable, and its field UserTemplate is false.
	Lookup(id string) (policy.Policy, policy.Status)
	// Synced reports whether the template cache is complete.
	Synced() bool
}

// Templates gives the template rules of this time and the user templates.
// *template.Source implements it. Rules returns false with the user
// templates off (docs/specs/06-writable-templates.md, section 7.3).
type Templates interface {
	Rules() (template.Rules, bool)
	// Entry gives the entry of a user template, in each status.
	Entry(id string) (template.Entry, bool)
	// Entries gives each entry, in each status, in the order of the IDs.
	Entries() []template.Entry
	// Create makes the ConfigMap of a new user template.
	// template.ErrExists means that Kubernetes has a ConfigMap with the
	// name.
	Create(ctx context.Context, id string, d template.Data) (template.Entry, error)
	// Update writes new data with the resource version that the caller
	// read. template.ErrConflict means that the ConfigMap changed.
	Update(ctx context.Context, id, version string, d template.Data) (template.Entry, error)
	// MarkDeleting puts a user template in deletion.
	// template.ErrDeleting means that the template was in deletion before
	// the call, and that the call wrote nothing.
	MarkDeleting(ctx context.Context, id string) error
}

// Instances gives access to the sandboxes of the templates.
type Instances interface {
	InstanceStatus(ref scope.Ref) string
	Instances(templateID string) []kube.Instance
	Start(ctx context.Context, req backend.Request) error
	Stop(ctx context.Context, ref scope.Ref) error
	Restart(ctx context.Context, req backend.Request) error
	// Delete stops a sandbox and deletes its data. The sandbox is then not
	// in the instance list.
	Delete(ctx context.Context, ref scope.Ref) error
	// Reset stops a sandbox and clears its files. The sandbox stays in the
	// instance list, and it does not start again.
	Reset(ctx context.Context, ref scope.Ref) error
	// WaitReady waits until the sandbox is ready, or until it is clear
	// that it does not start.
	WaitReady(ctx context.Context, ref scope.Ref)
	// Synced reports whether the data about the sandboxes is complete. It
	// does not tell if a sandbox can start: Start and Restart report that
	// with backend.ErrNotReady. The list, the status, and the operations
	// that stop or delete a sandbox must operate also when no sandbox can
	// start.
	Synced() bool
	// TemplateObjects gives the pods, the volumes, and the starts in
	// progress of a user template (docs/specs/06-writable-templates.md,
	// section 7.7). It does not count the objects of a file policy with the
	// ID. It changes nothing.
	TemplateObjects(id string) (pods, volumes, starts int)
	// ObjectsWithID is TemplateObjects with the objects of a file policy
	// that has or had the ID.
	ObjectsWithID(id string) (pods, volumes, starts int)
	// DeleteTemplate stops the pods and deletes the volumes of a template
	// until no object stays, or until the context ends. It returns the
	// objects that stay. It returns backend.ErrNotReady when the data
	// about the sandboxes is not complete.
	DeleteTemplate(ctx context.Context, id string) (pods, volumes, starts int, err error)
}

// operationWait is the maximum time that a start or restart operation
// waits for the sandbox. Open WebUI waits a maximum of 180 seconds for a
// management call (docs/protocol.md, section 4.6).
const operationWait = 90 * time.Second

// deleteWait is the maximum time that a delete call of a user template
// waits for the end of the pods and the volumes. After that time, the
// reaper continues the delete.
const deleteWait = 60 * time.Second

// textStartFailed is the reply to a start or restart operation while warren
// waits before the next start of a sandbox whose pods did not start
// (docs/specs/07-kata-microvm.md, section 5.3).
const textStartFailed = "The sandbox did not start. Examine the log of warren."

// Handler serves the management API. The caller must authenticate the
// request before it calls the handler.
type Handler struct {
	Policies Policies
	// Templates gives the template rules. Nil means that the user
	// templates are off, as the result false of Templates.Rules does.
	Templates Templates
	// Instances is nil in development mode. The instance operations are
	// then not available.
	Instances Instances
	// DefaultImage is the image of a policy that sets no image.
	DefaultImage string
	// IdleTimeout and MaxLifetime are the times of a policy that sets no
	// value: the values of the flags. Zero means "off".
	IdleTimeout, MaxLifetime time.Duration
	// Logger gets the audit records of the write calls of the user
	// templates. Nil means slog.Default.
	Logger *slog.Logger
}

// instanceContext is the body of an instance operation
// (docs/protocol.md, section 4.6).
type instanceContext struct {
	UserID  *string `json:"user_id"`
	ChatID  *string `json:"chat_id"`
	ModelID *string `json:"model_id"`
}

type instance struct {
	ID        string `json:"id"`
	ContextID string `json:"context_id"`
	Status    string `json:"status"`
}

const maxBodyBytes = 64 << 10

// maxTemplateBody is the maximum size of the body of a make call and of a
// change call. The limit of an instance operation is too small: a JSON
// escape can make a variable of 32 KiB longer than 64 KiB.
const maxTemplateBody = 256 << 10

// maxErrorText is the maximum number of bytes of an error text of
// Kubernetes in a log record.
const maxErrorText = 256

// templateData has the fields that the Open WebUI user interface reads.
// A null value means "the default of the server".
//
// IdleTimeoutMinutes and MaxLifetimeMinutes are the times in effect, in
// minutes, rounded up. They are never null, and 0 means "off". The names
// come from the documentation of Open WebUI (docs/protocol.md, section 4.6).
// They are output only.
type templateData struct {
	Name               string            `json:"name"`
	Scope              *string           `json:"scope"`
	Image              *string           `json:"image"`
	CPULimit           *string           `json:"cpu_limit"`
	MemoryLimit        *string           `json:"memory_limit"`
	Storage            *string           `json:"storage"`
	NetworkProfile     *string           `json:"network_profile"`
	Env                map[string]string `json:"env"`
	IdleTimeoutMinutes int64             `json:"idle_timeout_minutes"`
	MaxLifetimeMinutes int64             `json:"max_lifetime_minutes"`
}

type templateItem struct {
	ID   string       `json:"id"`
	Data templateData `json:"data"`
}

// status is the reply of the status call. The Open WebUI user interface
// reads the limits for its dialog. max_cpu is a JSON number: the dialog
// accepts a number or a string (docs/protocol.md, section 4.6).
type status struct {
	AllowedImages   string       `json:"allowed_images"`
	MaxCPU          *json.Number `json:"max_cpu"`
	MaxMemory       *string      `json:"max_memory"`
	MaxStorage      *string      `json:"max_storage"`
	NetworkProfiles []string     `json:"network_profiles"`
}

// toTemplate shows a policy in the form of an Open WebUI template. It does
// not show the environment variables: each person who manages the connection
// in Open WebUI can read a template.
func (h *Handler) toTemplate(p policy.Policy) templateItem {
	t := templateItem{ID: p.ID, Data: templateData{Name: p.Name}}
	// Open WebUI uses null for the shared scope.
	if p.Scope != scope.KindShared {
		s := string(p.Scope)
		t.Data.Scope = &s
	}
	text := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	image := p.Image
	if image == "" {
		image = h.DefaultImage
	}
	t.Data.Image = text(image)
	if cpu, ok := p.Resources.Limits[corev1.ResourceCPU]; ok {
		// The user interface of Open WebUI reads a decimal number of
		// processors (docs/protocol.md, section 4.6).
		t.Data.CPULimit = text(policy.CPUText(cpu))
	}
	if memory, ok := p.Resources.Limits[corev1.ResourceMemory]; ok {
		t.Data.MemoryLimit = text(memory.String())
	}
	if p.Storage.Size != nil {
		// All requests share this quantity, and String writes to it.
		size := p.Storage.Size.DeepCopy()
		t.Data.Storage = text(size.String())
	}
	t.Data.NetworkProfile = text(p.Network.Profile())
	t.Data.IdleTimeoutMinutes, t.Data.MaxLifetimeMinutes = h.times(p)
	return t
}

// times gives the two output fields idle_timeout_minutes and
// max_lifetime_minutes of a policy. The reaper uses the value of the
// policy, and the value of the flag for a policy that sets no value.
func (h *Handler) times(p policy.Policy) (idle, lifetime int64) {
	effective := func(v *time.Duration, def time.Duration) int64 {
		d := def
		if v != nil {
			d = *v
		}
		return minutes(d)
	}
	return effective(p.IdleTimeout, h.IdleTimeout), effective(p.MaxLifetime, h.MaxLifetime)
}

// fromEntry shows a user template with the data that the user set
// (docs/specs/06-writable-templates.md, section 5.5): a field that the user
// did not set is null, network_profile has the name of the profile, and env
// has only the variables of the user. The limits have the text of the
// request. The reply has no variable and no limit of the defaults or of
// templates.base. Only the two output fields come from the policy.
func (h *Handler) fromEntry(e template.Entry) templateItem {
	d := e.Data
	t := templateItem{ID: e.ID, Data: templateData{
		Name:           d.Name,
		Scope:          d.Scope,
		Image:          d.Image,
		CPULimit:       d.CPULimit,
		MemoryLimit:    d.MemoryLimit,
		Storage:        d.Storage,
		NetworkProfile: d.NetworkProfile,
		Env:            d.Env,
	}}
	t.Data.IdleTimeoutMinutes, t.Data.MaxLifetimeMinutes = h.times(e.Policy)
	return t
}

// userTemplate shows a usable or a blocked user template from its entry.
// It returns false for each other status, and with the function off.
func (h *Handler) userTemplate(id string) (templateItem, bool) {
	if h.Templates == nil {
		return templateItem{}, false
	}
	e, ok := h.Templates.Entry(id)
	if !ok || (e.Status != policy.StatusUsable && e.Status != policy.StatusBlocked) {
		return templateItem{}, false
	}
	return h.fromEntry(e), true
}

// status makes the reply of the status call. With the user templates off,
// the reply has only the names of the network settings that a file policy
// can show. With the function on, it has the limits of the template rules
// (docs/specs/06-writable-templates.md, section 5.1). The handler reads the
// rules one time.
func (h *Handler) status() status {
	var rules template.Rules
	on := false
	if h.Templates != nil {
		rules, on = h.Templates.Rules()
	}
	if !on {
		return status{NetworkProfiles: []string{"internet", "none", "custom"}}
	}
	limits := rules.Limits()
	cpu := json.Number(policy.CPUText(limits.CPU))
	memory, storage := limits.Memory.String(), limits.Storage.String()
	// The Open WebUI user interface ignores an item that contains "*".
	// The field cannot say that the server permits no image: an empty
	// text means "each image" for the orchestrator.
	return status{
		AllowedImages:   strings.Join(rules.AllowedImages(), ","),
		MaxCPU:          &cpu,
		MaxMemory:       &memory,
		MaxStorage:      &storage,
		NetworkProfiles: rules.ProfileNames(),
	}
}

// minutes gives a time in whole minutes, rounded up.
func minutes(d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	n := int64(d / time.Minute)
	if d%time.Minute != 0 {
		n++
	}
	return n
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Open WebUI sends no identity header on a management call
	// (docs/protocol.md, section 4.6). A request with an identity header is
	// a tool call or an agent call. A sandbox can change the path of such a
	// call, thus it must never get to the management API.
	if HasIdentityHeader(r.Header) {
		httpx.InfoFrom(r.Context()).Detail = "management path on a sandbox request"
		httpx.Error(w, http.StatusForbidden, "Forbidden")
		return
	}
	// A template ID is a DNS label. No management path needs an encoded
	// character, and an encoded "/" must not become a path separator.
	if strings.Contains(r.URL.EscapedPath(), "%") {
		httpx.Error(w, http.StatusNotFound, "Not found")
		return
	}
	path := r.URL.Path
	switch {
	case path == "/api/v1/terminals/status":
		if !allow(w, r, http.MethodGet) {
			return
		}
		httpx.WriteJSON(w, http.StatusOK, h.status())

	case path == templatesPath:
		if r.Method == http.MethodPost {
			h.createTemplate(w, r)
			return
		}
		if r.Method != http.MethodGet {
			// With the user templates off, the reply is the reply of the
			// read-only templates.
			if _, on := h.rules(); !on {
				methodNotAllowed(w, "GET")
			} else {
				methodNotAllowed(w, "GET, POST")
			}
			return
		}
		// A list with no user templates is wrong before the template
		// cache is complete.
		if !h.Policies.Synced() {
			unavailable(w, "5", template.TextNotReady)
			return
		}
		list := h.Policies.List()
		out := make([]templateItem, 0, len(list))
		for _, p := range list {
			if !p.UserTemplate {
				out = append(out, h.toTemplate(p))
			} else if t, ok := h.userTemplate(p.ID); ok {
				// The reply comes from the stored data, not from
				// the policy.
				out = append(out, t)
			}
		}
		httpx.WriteJSON(w, http.StatusOK, out)

	case strings.HasPrefix(path, templatesPath+"/"):
		h.serveTemplate(w, r, strings.TrimPrefix(path, templatesPath+"/"))

	default:
		httpx.Error(w, http.StatusNotFound, "Not found")
	}
}

// HasIdentityHeader reports whether a request has a header that Open WebUI
// sends only on sandbox traffic.
func HasIdentityHeader(h http.Header) bool {
	for name := range h {
		if name == scope.HeaderUserID || name == scope.HeaderSessionID || strings.HasPrefix(name, "X-Terminal-") {
			return true
		}
	}
	return false
}

func (h *Handler) serveTemplate(w http.ResponseWriter, r *http.Request, rest string) {
	id, sub, hasSub := strings.Cut(rest, "/")
	p, status := h.Policies.Lookup(id)
	if !hasSub {
		switch r.Method {
		case http.MethodGet:
			h.readTemplate(w, id, p, status)
		case http.MethodPatch:
			h.changeTemplate(w, r, id)
		case http.MethodDelete:
			h.deleteTemplate(w, r, id)
		default:
			// With the user templates off, the replies are the replies of
			// the read-only templates: an unknown ID first gets "not
			// found".
			_, on := h.rules()
			switch {
			case on:
				methodNotAllowed(w, "GET, PATCH, DELETE")
			case status != policy.StatusUsable:
				httpx.Error(w, http.StatusNotFound, template.TextNotFound)
			default:
				methodNotAllowed(w, "GET")
			}
		}
		return
	}
	// The instance calls (docs/specs/06-writable-templates.md, section
	// 7.3). A held template has no scope, thus warren cannot find a
	// sandbox. The conditions "held" and "not known" can end with no
	// action of a person.
	switch status {
	case policy.StatusUsable, policy.StatusBlocked:
	case policy.StatusHeld:
		unavailable(w, "30", template.TextHeld)
		return
	case policy.StatusUnknown:
		unavailable(w, "5", template.TextNotReady)
		return
	default:
		httpx.Error(w, http.StatusNotFound, template.TextNotFound)
		return
	}
	switch {
	case h.Instances != nil && !h.Instances.Synced():
		// Without the data about the sandboxes, a reply would be wrong.
		w.Header().Set("Retry-After", "5")
		httpx.Error(w, http.StatusServiceUnavailable, "The server starts. Try again in a short time.")

	case sub == "instances" && r.Method == http.MethodGet:
		out := []instance{}
		if h.Instances != nil {
			for _, i := range h.Instances.Instances(p.ID) {
				out = append(out, instance{ID: i.ID, ContextID: i.ContextID, Status: i.Status})
			}
		}
		httpx.WriteJSON(w, http.StatusOK, out)

	case sub == "instance" && r.Method == http.MethodGet:
		// Open WebUI sends the context in the query and reads "status".
		q := r.URL.Query()
		ref, ok := h.instanceRef(w, p, q.Get("user_id"), q.Get("chat_id"), q.Get("model_id"))
		if !ok {
			return
		}
		status := kube.StatusRunning
		if h.Instances != nil {
			status = h.Instances.InstanceStatus(ref)
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": status})

	case (sub == "start" || sub == "stop" || sub == "restart" || sub == "reset") && r.Method == http.MethodPost,
		sub == "instance" && r.Method == http.MethodDelete:
		h.instanceOperation(w, r, p, sub)

	case sub == "instance", sub == "instances", sub == "start", sub == "stop", sub == "restart", sub == "reset":
		methodNotAllowed(w, "GET, POST, DELETE")

	default:
		httpx.Error(w, http.StatusNotFound, "Not found")
	}
}

// readTemplate serves the read of one template
// (docs/specs/06-writable-templates.md, section 5.5). Before the template
// cache is complete, the source finds a file policy, and the status of each
// other ID is "not known": a reply "not found" is wrong in that time.
func (h *Handler) readTemplate(w http.ResponseWriter, id string, p policy.Policy, status policy.Status) {
	switch status {
	case policy.StatusUsable, policy.StatusBlocked:
		if !p.UserTemplate {
			httpx.WriteJSON(w, http.StatusOK, h.toTemplate(p))
			return
		}
		if t, ok := h.userTemplate(id); ok {
			httpx.WriteJSON(w, http.StatusOK, t)
			return
		}
		// The template changed after the lookup.
		httpx.Error(w, http.StatusNotFound, template.TextNotFound)
	case policy.StatusHeld:
		unavailable(w, "30", template.TextHeld)
	case policy.StatusUnknown:
		unavailable(w, "5", template.TextNotReady)
	default:
		httpx.Error(w, http.StatusNotFound, template.TextNotFound)
	}
}

// unavailable writes the status 503 with the header Retry-After.
func unavailable(w http.ResponseWriter, retryAfter, text string) {
	w.Header().Set("Retry-After", retryAfter)
	httpx.Error(w, http.StatusServiceUnavailable, text)
}

// instanceRef finds the sandbox for a template and a context. A context
// that is not complete gives status 409, as Open WebUI does.
func (h *Handler) instanceRef(w http.ResponseWriter, p policy.Policy, userID, chatID, modelID string) (scope.Ref, bool) {
	for _, v := range []string{userID, chatID, modelID} {
		if err := scope.ValidateID(v); err != nil {
			httpx.Error(w, http.StatusBadRequest, "Invalid context")
			return scope.Ref{}, false
		}
	}
	ref, err := scope.Resolve(p.Scope, scope.Identity{UserID: userID, TemplateID: p.ID, ChatID: chatID, ModelID: modelID})
	if err != nil {
		httpx.Error(w, http.StatusConflict, "The context of the terminal is not complete: "+err.Error())
		return scope.Ref{}, false
	}
	// A user template must not use a sandbox of a file policy with its ID.
	ref.UserTemplate = p.UserTemplate
	return ref, true
}

func (h *Handler) instanceOperation(w http.ResponseWriter, r *http.Request, p policy.Policy, op string) {
	if h.Instances == nil {
		notImplemented(w)
		return
	}
	var body instanceContext
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&body); err != nil {
		httpx.Error(w, http.StatusBadRequest, "The body must be a JSON object with user_id, chat_id, and model_id")
		return
	}
	value := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	userID := value(body.UserID)
	ref, ok := h.instanceRef(w, p, userID, value(body.ChatID), value(body.ModelID))
	if !ok {
		return
	}
	req := backend.Request{Ref: ref, UserID: userID}
	info := httpx.InfoFrom(r.Context())
	info.UserID, info.Template, info.Context, info.Sandbox = userID, ref.TemplateID, ref.ContextID(), ref.Name()
	info.Detail = "instance operation: " + op
	// For the user scope, the user ID of the body is the user of the
	// sandbox. A policy with a user list gives no sandbox to other users.
	// The stop, delete, and reset operations start nothing, thus they stay
	// possible for a user that is not in the list.
	if p.Scope == scope.KindUser && !p.Allows(userID) && (op == "start" || op == "restart") {
		info.Detail += ": the policy does not permit the user"
		httpx.Error(w, http.StatusForbidden, "The policy of this terminal does not permit this user")
		return
	}

	var err error
	switch op {
	case "start":
		err = h.Instances.Start(r.Context(), req)
	case "restart":
		err = h.Instances.Restart(r.Context(), req)
	case "stop":
		// The files of the sandbox stay.
		err = h.Instances.Stop(r.Context(), ref)
	case "reset":
		// The files go away, and the instance stays as a stopped instance.
		err = h.Instances.Reset(r.Context(), ref)
	default: // "instance" with DELETE
		// Open WebUI tells the person that a delete removes the instance
		// and its files (docs/protocol.md, section 4.6).
		err = h.Instances.Delete(r.Context(), ref)
	}
	var rules *backend.RulesError
	switch {
	case errors.As(err, &rules):
		// A blocked template starts no sandbox, also when its pod
		// operates. The text names the field: a person who manages the
		// template can correct it (docs/specs/06-writable-templates.md,
		// section 7.5).
		info.Detail += ": template rules: " + rules.Field()
		httpx.Error(w, http.StatusConflict, template.BlockedText(rules.Violation))
		return
	case errors.Is(err, backend.ErrLimit):
		httpx.Error(w, http.StatusTooManyRequests, "The user has too many terminals")
		return
	case errors.Is(err, backend.ErrVolumeLimit):
		httpx.Error(w, http.StatusTooManyRequests, "The user has too many terminal volumes")
		return
	case errors.Is(err, backend.ErrCapacity):
		w.Header().Set("Retry-After", "30")
		httpx.Error(w, http.StatusServiceUnavailable, "The server has no capacity for a new terminal")
		return
	case errors.Is(err, backend.ErrNotReady):
		w.Header().Set("Retry-After", "5")
		httpx.Error(w, http.StatusServiceUnavailable, "The server starts. Try again in a short time.")
		return
	case errors.Is(err, backend.ErrStartFailed):
		// The pods of the sandbox did not start, and warren waits before
		// the next start (docs/specs/07-kata-microvm.md, section 5.3).
		info.Detail += ": start failed"
		httpx.Error(w, http.StatusBadGateway, textStartFailed)
		return
	case err != nil:
		info.Detail += ": " + err.Error()
		httpx.Error(w, http.StatusBadGateway, "The operation was not successful")
		return
	}
	if op == "start" || op == "restart" {
		// Open WebUI shows each status that is not "running" as stopped.
		// Wait for the sandbox, so that the reply shows the result.
		ctx, cancel := context.WithTimeout(r.Context(), operationWait)
		h.Instances.WaitReady(ctx, ref)
		cancel()
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": h.Instances.InstanceStatus(ref)})
}

func notImplemented(w http.ResponseWriter) {
	httpx.Error(w, http.StatusNotImplemented, "This operation is not available")
}

func allow(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	methodNotAllowed(w, method)
	return false
}

func methodNotAllowed(w http.ResponseWriter, allowed string) {
	w.Header().Set("Allow", allowed)
	httpx.Error(w, http.StatusMethodNotAllowed, "Method not allowed")
}

// textReadOnly is the text of a write call for a file policy, and of a make
// call with the user templates off.
const textReadOnly = "Templates are read-only. An administrator defines them in the warren configuration."

// logger returns the logger of the audit records.
func (h *Handler) logger() *slog.Logger {
	if h.Logger != nil {
		return h.Logger
	}
	return slog.Default()
}

// rules returns the template rules of this time, and false with the user
// templates off. A call reads the rules one time, and uses that value for
// the complete call.
func (h *Handler) rules() (template.Rules, bool) {
	if h.Templates == nil {
		return template.Rules{}, false
	}
	return h.Templates.Rules()
}

// writeCall is one write call of a template, for its replies and its audit
// records (docs/specs/06-writable-templates.md, sections 5.6 and 5.7).
type writeCall struct {
	h *Handler
	w http.ResponseWriter
	// operation is "create", "change", or "delete".
	operation string
	// id is the template ID of the call. It is text of the client: it goes
	// into a record only when it has the form of a template ID.
	id string
}

// refuse sends an error reply, and writes the audit record "template write
// refused". field is the field of a status 422, or empty. text is a text of
// section 5.6 of the specification: it never has a value of the request.
//
// With the user templates off, the call writes no record: the behaviour is
// then the behaviour of the read-only templates (R1).
func (c writeCall) refuse(status int, field, text string) {
	if _, on := c.h.rules(); !on {
		httpx.Error(c.w, status, text)
		return
	}
	attrs := []any{"log", "audit"}
	if template.ValidID(c.id) {
		attrs = append(attrs, "template", c.id)
	}
	attrs = append(attrs, "operation", c.operation, "status", status)
	if field != "" {
		attrs = append(attrs, "field", field)
	}
	c.h.logger().Warn("template write refused", attrs...)
	httpx.Error(c.w, status, text)
}

// unavailable refuses the call with the status 503 and the header
// Retry-After.
func (c writeCall) unavailable(retryAfter, text string) {
	c.w.Header().Set("Retry-After", retryAfter)
	c.refuse(http.StatusServiceUnavailable, "", text)
}

// invalid refuses the call with the status 422 and the text of a violation.
func (c writeCall) invalid(v *template.Violation) {
	c.refuse(http.StatusUnprocessableEntity, v.Field, v.Text)
}

// writeFailed refuses a write that Kubernetes refused. The text of
// Kubernetes goes only to the log.
func (c writeCall) writeFailed(err error) {
	text := err.Error()
	if len(text) > maxErrorText {
		text = text[:maxErrorText]
	}
	c.h.logger().Warn("warren cannot write a user template", "template", c.id, "operation", c.operation, "error", text)
	c.refuse(http.StatusBadGateway, "", template.TextWrite)
}

// ready refuses the call when the user templates are off, when the handler
// has no data about the sandboxes, or when the caches are not complete. off
// is the status for the user templates off. It returns the template rules
// of this time.
func (c writeCall) ready(off int, offText string) (template.Rules, bool) {
	rules, on := c.h.rules()
	switch {
	case !on:
		c.refuse(off, "", offText)
	case c.h.Instances == nil:
		// Development mode has no sandbox data. The user templates are
		// then off, and this case does not occur.
		c.refuse(http.StatusNotImplemented, "", "This operation is not available")
	case !c.h.Policies.Synced() || !c.h.Instances.Synced():
		// The checks of the objects of a template need the caches.
		c.unavailable("5", template.TextNotReady)
	default:
		return rules, true
	}
	return template.Rules{}, false
}

// filePolicy reports whether a file policy has the ID. A file policy is
// always usable, and its field UserTemplate is false.
func (h *Handler) filePolicy(id string) bool {
	p, status := h.Policies.Lookup(id)
	return status == policy.StatusUsable && !p.UserTemplate
}

// readTemplateBody reads the body of a make call or a change call. It
// returns false for a body of more than maxTemplateBody, and for a body
// that is not a JSON object.
func readTemplateBody(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, []byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxTemplateBody))
	if err != nil {
		return nil, nil, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		return nil, nil, false
	}
	return fields, body, true
}

// createTemplate serves the make call (docs/specs/06-writable-templates.md,
// section 5.2). The conditions come in the sequence of the table of that
// section.
func (h *Handler) createTemplate(w http.ResponseWriter, r *http.Request) {
	c := writeCall{h: h, w: w, operation: "create"}
	rules, ok := c.ready(http.StatusForbidden, textReadOnly)
	if !ok {
		return
	}
	fields, _, ok := readTemplateBody(w, r)
	var data map[string]json.RawMessage
	if !ok || json.Unmarshal(fields["data"], &data) != nil || data == nil {
		c.refuse(http.StatusBadRequest, "", template.TextBody)
		return
	}
	// A JSON value that is not a string gives an empty ID.
	_ = json.Unmarshal(fields["id"], &c.id)
	if !template.ValidID(c.id) {
		// The handler never makes the name of an object from such an ID.
		c.refuse(http.StatusUnprocessableEntity, "id", template.TextID)
		return
	}
	id := c.id
	// A template in deletion and a held template have a ConfigMap.
	if _, exists := h.Templates.Entry(id); exists || h.filePolicy(id) {
		c.refuse(http.StatusConflict, "", template.TextExists)
		return
	}
	// The pods and the volumes of a previous template or of a previous file
	// policy with the ID. Without this check, the users of the new template
	// would get the files of the previous template. For a volume of a file
	// policy, the start of the new template would fail.
	if pods, volumes, starts := h.Instances.ObjectsWithID(id); pods+volumes+starts > 0 {
		c.refuse(http.StatusConflict, "", template.TextObjects)
		return
	}
	// The count reads the cache. Calls at the same time can make more
	// templates than the maximum, by the number of these calls.
	if len(h.Templates.Entries()) >= rules.MaxTemplates() {
		c.refuse(http.StatusTooManyRequests, "", template.TextMaximum)
		return
	}
	d, v := template.ParseData(fields["data"])
	if v == nil {
		_, v = rules.Policy(id, d)
	}
	if v != nil {
		c.invalid(v)
		return
	}
	e, err := h.Templates.Create(r.Context(), id, d)
	switch {
	case errors.Is(err, template.ErrExists):
		c.refuse(http.StatusConflict, "", template.TextExists)
		return
	case err != nil:
		c.writeFailed(err)
		return
	}
	h.logger().Info("template created", h.auditFields(id, d)...)
	// Open WebUI makes the selector from the ID of the reply.
	t := h.fromEntry(e)
	t.ID = id
	httpx.WriteJSON(w, http.StatusOK, t)
}

// changeTemplate serves the change call (docs/specs/06-writable-templates.md,
// section 5.3). A field of the body replaces the value, also with the value
// null. A field that is not in the body keeps its value. A person can
// change a blocked template: this is the method to correct it.
func (h *Handler) changeTemplate(w http.ResponseWriter, r *http.Request, id string) {
	c := writeCall{h: h, w: w, operation: "change", id: id}
	if h.filePolicy(id) {
		c.refuse(http.StatusForbidden, "", textReadOnly)
		return
	}
	rules, ok := c.ready(http.StatusNotFound, template.TextNotFound)
	if !ok {
		return
	}
	e, ok := h.Templates.Entry(id)
	switch {
	case !ok || e.Status == policy.StatusDeleting:
		c.refuse(http.StatusNotFound, "", template.TextNotFound)
		return
	case e.Status == policy.StatusHeld:
		c.unavailable("30", template.TextHeld)
		return
	}
	_, body, ok := readTemplateBody(w, r)
	if !ok {
		c.refuse(http.StatusBadRequest, "", template.TextBody)
		return
	}
	d, v := template.MergeData(e.Data, body)
	if v == nil {
		_, v = rules.Policy(id, d)
	}
	if v != nil {
		c.invalid(v)
		return
	}
	// The names and the labels of the sandboxes depend on the scope. An
	// object of a previous scope counts, also in deletion. An object of a
	// file policy with the ID does not count: the person cannot delete it.
	if scopeName(e.Data.Scope) != scopeName(d.Scope) {
		if pods, volumes, starts := h.Instances.TemplateObjects(id); pods+volumes+starts > 0 {
			c.refuse(http.StatusConflict, "", template.TextScopeChange)
			return
		}
	}
	changed, err := h.Templates.Update(r.Context(), id, e.Version, d)
	switch {
	case errors.Is(err, template.ErrConflict):
		c.refuse(http.StatusConflict, "", template.TextConflict)
		return
	case errors.Is(err, template.ErrNotFound):
		// The ConfigMap went away after the read of the cache.
		c.refuse(http.StatusNotFound, "", template.TextNotFound)
		return
	case err != nil:
		c.writeFailed(err)
		return
	}
	h.logger().Info("template changed", append(h.auditFields(id, d), "changed", changedFields(e.Data, d))...)
	httpx.WriteJSON(w, http.StatusOK, h.fromEntry(changed))
}

// deleteTemplate serves the delete call (docs/specs/06-writable-templates.md,
// sections 5.4 and 7.7). It puts the template in deletion, then it stops the
// sandboxes and deletes the volumes of the template for a maximum of
// deleteWait. The reaper continues the delete, and it deletes the
// ConfigMap. The delete call is possible in each status of a user template.
func (h *Handler) deleteTemplate(w http.ResponseWriter, r *http.Request, id string) {
	c := writeCall{h: h, w: w, operation: "delete", id: id}
	if h.filePolicy(id) {
		c.refuse(http.StatusForbidden, "", textReadOnly)
		return
	}
	if _, ok := c.ready(http.StatusNotFound, template.TextNotFound); !ok {
		return
	}
	if _, ok := h.Templates.Entry(id); !ok {
		c.refuse(http.StatusNotFound, "", template.TextNotFound)
		return
	}
	// The store reads the ConfigMap again and tries one more time for a
	// conflict of the resource version. A template in deletion gets no
	// second write.
	err := h.Templates.MarkDeleting(r.Context(), id)
	switch {
	case errors.Is(err, template.ErrDeleting):
	case errors.Is(err, template.ErrNotFound):
		c.refuse(http.StatusNotFound, "", template.TextNotFound)
		return
	case err != nil:
		c.writeFailed(err)
		return
	}
	// Only the call that wrote the annotation writes the record. A second
	// delete call writes no such record, also when two calls come at the
	// same time.
	if err == nil {
		pods, volumes, _ := h.Instances.TemplateObjects(id)
		h.logger().Info("template delete started", "log", "audit", "template", id, "pods", pods, "volumes", volumes)
	}
	ctx, cancel := context.WithTimeout(r.Context(), deleteWait)
	pods, volumes, starts, err := h.Instances.DeleteTemplate(ctx, id)
	cancel()
	switch {
	case errors.Is(err, backend.ErrNotReady):
		c.unavailable("5", template.TextNotReady)
		return
	case err != nil:
		c.writeFailed(err)
		return
	}
	if pods+volumes+starts == 0 {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"id": id, "deleted": true})
		return
	}
	// After the annotation, the delete always continues. A reply with an
	// error status would tell the person that nothing changed. Open WebUI
	// reads no field of this reply.
	h.logger().Warn("the delete of a user template is not complete. The reaper continues it.",
		"template", id, "pods", pods, "volumes", volumes)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"id": id, "deleted": false, "pending": true})
}

// scopeName returns the scope of the data of a user template. null is the
// shared scope.
func scopeName(s *string) string {
	if s == nil {
		return string(scope.KindShared)
	}
	return *s
}

// auditFields returns the fields of the audit records "template created" and
// "template changed" for data that Rules.Policy accepted. The values have
// the forms of the rules: the scope, the name of the profile, and the
// names of the variables. The records have no name of the template, no
// text of the image, and no value of a variable: a user selects these
// texts.
func (h *Handler) auditFields(id string, d template.Data) []any {
	profile := ""
	if d.NetworkProfile != nil {
		profile = *d.NetworkProfile
	}
	variables := slices.Sorted(maps.Keys(d.Env))
	if variables == nil {
		variables = []string{}
	}
	return []any{"log", "audit", "template", id, "scope", scopeName(d.Scope), "image", d.Image != nil,
		"network_profile", profile, "variables", variables}
}

// changedFields returns the names of the fields that have a new value, in
// the sequence of the fields.
func changedFields(old, d template.Data) []string {
	same := func(a, b *string) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	changed := []string{}
	for _, f := range []struct {
		name string
		same bool
	}{
		{template.FieldName, old.Name == d.Name},
		{template.FieldScope, same(old.Scope, d.Scope)},
		{template.FieldImage, same(old.Image, d.Image)},
		{template.FieldCPULimit, same(old.CPULimit, d.CPULimit)},
		{template.FieldMemoryLimit, same(old.MemoryLimit, d.MemoryLimit)},
		{template.FieldStorage, same(old.Storage, d.Storage)},
		{template.FieldNetworkProfile, same(old.NetworkProfile, d.NetworkProfile)},
		{template.FieldEnv, (old.Env == nil) == (d.Env == nil) && maps.Equal(old.Env, d.Env)},
	} {
		if !f.same {
			changed = append(changed, f.name)
		}
	}
	return changed
}

package kube

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/scope"
	"github.com/coderpunch/warren/internal/template"
)

// The tests in this file make the policies of user templates with the
// package template, as template.Source does. Only the tests import that
// package: the package kube does not import it
// (docs/specs/06-writable-templates.md, section 7.2).

// rulesFile has template rules and one file policy with the values of
// templates.base. The pod of the file policy is the reference for the pod
// of a user template.
const rulesFile = `
defaults:
  env: {GREETING: hello, KEEP: default}
templates:
  enabled: true
  scopes: [user, chat, shared]
  limits: {cpu: 2, memory: 4Gi, storage: 10Gi}
  allowedImages: ["registry.example/terminals/*"]
  networkProfiles:
    internet: {}
  base:
    runtimeClassName: gvisor
    idleTimeout: 45m
    command: [/usr/local/bin/start, --flag]
    env: {TEAM: blue, BASE_REF: "$(OPEN_TERMINAL_API_KEY)"}
policies:
  - id: file
    name: File
    scope: user
    image: registry.example/terminals/app:1
    runtimeClassName: gvisor
    idleTimeout: 45m
    command: [/usr/local/bin/start, --flag]
    env: {TEAM: blue}
`

// Template IDs in the form of a UUID.
const (
	podTemplateID     = "0b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"
	chatTemplateID    = "1b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"
	reservedTemplate  = "2b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"
	baseNameTemplate  = "3b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"
	templateUserAlice = "alice"
)

// rulesEnv makes a test environment with the file of rulesFile, and the
// template rules of that file.
func rulesEnv(t *testing.T) (*testEnv, *templatePolicies, template.Rules) {
	t.Helper()
	set := parsePolicies(t, rulesFile)
	var tp *templatePolicies
	e := newTestEnv(t, func(c *Config) {
		tp = newTemplatePolicies(policy.NewStore(set))
		c.Policies = tp
	})
	return e, tp, template.NewRules(set.TemplateRules())
}

func textOf(s string) *string { return &s }

// podOfTemplate returns the pod with the template label of an ID.
func (e *testEnv) podOfTemplate(id string) corev1.Pod {
	e.t.Helper()
	for _, p := range e.pods() {
		if p.Labels[LabelTemplate] == id {
			return p
		}
	}
	e.t.Fatalf("no pod of the template %s", id)
	return corev1.Pod{}
}

// envOf returns the variables of the container of a pod by name.
func envOf(pod corev1.Pod) map[string]corev1.EnvVar {
	out := map[string]corev1.EnvVar{}
	for _, v := range pod.Spec.Containers[0].Env {
		out[v.Name] = v
	}
	return out
}

// The pod of a user template has the fixed security settings of
// isolation.md, section 2: they are the settings of the pod of a file
// policy. It has the values of templates.base: the runtime class, the idle
// time, and the command. It has the variables of the template, each variable
// of defaults.env and base.env that the template does not set, and the
// value of the template for a name of defaults.env. A "$" from the template
// and from base.env becomes "$$", and cpu_limit "0.50" gives the CPU limit
// 500m (docs/specs/06-writable-templates.md, R6, sections 5.5, 6, and 9).
func TestPodOfAUserTemplate(t *testing.T) {
	e, tp, rules := rulesEnv(t)
	d := template.Data{
		Name:           "Mine",
		Scope:          textOf("user"),
		Image:          textOf("registry.example/terminals/app:1"),
		CPULimit:       textOf("0.50"),
		MemoryLimit:    textOf("512Mi"),
		Storage:        textOf("2Gi"),
		NetworkProfile: textOf("internet"),
		Env:            map[string]string{"GREETING": "hi", "A": "$(OPEN_TERMINAL_API_KEY)"},
	}
	p, v := rules.Policy(podTemplateID, d)
	if v != nil {
		t.Fatalf("violation %+v", v)
	}
	tp.set(podTemplateID, p, policy.StatusUsable)
	e.acquire(templateRef(podTemplateID, templateUserAlice)).Release()
	e.acquire(templateRef("file", templateUserAlice)).Release()
	pod := e.podOfTemplate(podTemplateID)
	ref := e.podOfTemplate("file")

	// The fixed settings.
	spec, refSpec := pod.Spec, ref.Spec
	if !reflect.DeepEqual(spec.SecurityContext, refSpec.SecurityContext) {
		t.Errorf("the security context of the pod %+v, want %+v", spec.SecurityContext, refSpec.SecurityContext)
	}
	sc := spec.SecurityContext
	if sc == nil || sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot || sc.RunAsUser == nil || *sc.RunAsUser == 0 ||
		sc.SeccompProfile == nil || sc.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Errorf("the security context of the pod %+v", sc)
	}
	c, refC := spec.Containers[0], refSpec.Containers[0]
	if !reflect.DeepEqual(c.SecurityContext, refC.SecurityContext) {
		t.Errorf("the security context of the container %+v, want %+v", c.SecurityContext, refC.SecurityContext)
	}
	csc := c.SecurityContext
	if csc == nil || csc.AllowPrivilegeEscalation == nil || *csc.AllowPrivilegeEscalation || csc.Privileged == nil || *csc.Privileged ||
		csc.ReadOnlyRootFilesystem == nil || !*csc.ReadOnlyRootFilesystem || csc.Capabilities == nil ||
		!reflect.DeepEqual(csc.Capabilities.Drop, []corev1.Capability{"ALL"}) || len(csc.Capabilities.Add) != 0 {
		t.Errorf("the security context of the container %+v", csc)
	}
	if spec.AutomountServiceAccountToken == nil || *spec.AutomountServiceAccountToken || spec.EnableServiceLinks == nil || *spec.EnableServiceLinks {
		t.Error("the pod gets a service account token or the addresses of the services")
	}
	if spec.HostNetwork || spec.HostPID || spec.HostIPC || spec.ShareProcessNamespace != nil ||
		!reflect.DeepEqual(spec.HostUsers, refSpec.HostUsers) || spec.ServiceAccountName != refSpec.ServiceAccountName {
		t.Errorf("the pod has a setting of the node: %+v", spec)
	}
	if !reflect.DeepEqual(c.Args, refC.Args) || !reflect.DeepEqual(c.Ports, refC.Ports) || c.WorkingDir != refC.WorkingDir ||
		!reflect.DeepEqual(c.VolumeMounts, refC.VolumeMounts) || !reflect.DeepEqual(c.ReadinessProbe, refC.ReadinessProbe) ||
		!reflect.DeepEqual(c.StartupProbe, refC.StartupProbe) || len(spec.Volumes) != len(refSpec.Volumes) {
		t.Errorf("the container %+v, want the settings of %+v", c, refC)
	}
	for i, vol := range spec.Volumes {
		if vol.HostPath != nil || (vol.PersistentVolumeClaim == nil) != (refSpec.Volumes[i].PersistentVolumeClaim == nil) {
			t.Errorf("volume %d: %+v", i, vol)
		}
	}

	// The values of base and of the template.
	if spec.RuntimeClassName == nil || *spec.RuntimeClassName != "gvisor" {
		t.Errorf("runtime class %v, want gvisor", spec.RuntimeClassName)
	}
	if fmt.Sprint(c.Command) != "[/usr/local/bin/start --flag]" || !reflect.DeepEqual(c.Command, refC.Command) {
		t.Errorf("command %v, want the command of base", c.Command)
	}
	if pod.Annotations[AnnotationIdleTimeout] != "45m0s" {
		t.Errorf("idle time %q, want the time of base", pod.Annotations[AnnotationIdleTimeout])
	}
	if c.Image != "registry.example/terminals/app:1" {
		t.Errorf("image %q", c.Image)
	}
	if got := c.Resources.Limits.Cpu().String(); got != "500m" {
		t.Errorf("CPU limit %s, want 500m", got)
	}
	if got := c.Resources.Limits.Memory().String(); got != "512Mi" {
		t.Errorf("memory limit %s, want 512Mi", got)
	}
	env := envOf(pod)
	for name, want := range map[string]string{
		"GREETING": "hi",
		"KEEP":     "default",
		"TEAM":     "blue",
		"A":        "$$(OPEN_TERMINAL_API_KEY)",
		"BASE_REF": "$$(OPEN_TERMINAL_API_KEY)",
	} {
		if env[name].Value != want || env[name].ValueFrom != nil {
			t.Errorf("variable %s = %+v, want %q", name, env[name], want)
		}
	}
	key := env[keyVariable]
	if key.Value != "" || key.ValueFrom == nil || key.ValueFrom.SecretKeyRef == nil {
		t.Errorf("the key is not a reference to the Secret: %+v", key)
	}
	for _, name := range []string{"OPEN_TERMINAL_ISOLATED", "OPEN_TERMINAL_MULTI_USER", "HOME"} {
		if env[name] != envOf(ref)[name] {
			t.Errorf("variable %s = %+v, want the value of a file policy", name, env[name])
		}
	}
}

// A user template with the scope chat makes no volume: the storage type is
// the default of the scope (docs/specs/06-writable-templates.md, section 4).
func TestChatTemplateMakesNoVolume(t *testing.T) {
	e, tp, rules := rulesEnv(t)
	p, v := rules.Policy(chatTemplateID, template.Data{Name: "Chat", Scope: textOf("chat")})
	if v != nil {
		t.Fatalf("violation %+v", v)
	}
	tp.set(chatTemplateID, p, policy.StatusUsable)
	req := backend.Request{Ref: scope.Ref{TemplateID: chatTemplateID, Kind: scope.KindChat, Value: "c1", UserTemplate: true}, UserID: templateUserAlice}
	e.acquire(req).Release()
	pod := e.podOfTemplate(chatTemplateID)
	if pod.Labels[LabelScope] != string(scope.KindChat) {
		t.Errorf("scope label %q", pod.Labels[LabelScope])
	}
	for _, vol := range pod.Spec.Volumes {
		if vol.PersistentVolumeClaim != nil {
			t.Errorf("the pod uses a volume: %+v", vol)
		}
	}
	if n := len(e.volumes()); n != 0 {
		t.Errorf("%d volumes, want 0", n)
	}
}

// A ConfigMap that a person made with kubectl, with a reserved name or a
// name of base.env: the template cache gives the status blocked, the start
// returns backend.ErrTemplateRules, and no pod, Secret, or volume exists
// (docs/specs/06-writable-templates.md, R5).
func TestConfigMapWithARefusedVariable(t *testing.T) {
	e, tp, rules := rulesEnv(t)
	client := fake.NewSimpleClientset()
	contents := map[string]string{
		reservedTemplate: `{"version": 1, "data": {"name": "x", "scope": "user", "env": {"OPEN_TERMINAL_API_KEY": "chosen"}}}`,
		baseNameTemplate: `{"version": 1, "data": {"name": "x", "scope": "user", "env": {"TEAM": "red"}}}`,
	}
	for id, content := range contents {
		cm := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      template.ObjectName(id),
				Namespace: testNamespace,
				Labels:    map[string]string{template.LabelKind: template.KindValue},
			},
			Data: map[string]string{template.DataKey: content},
		}
		if _, err := client.CoreV1().ConfigMaps(testNamespace).Create(context.Background(), cm, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	store, err := template.NewStore(template.StoreConfig{
		Client: client, Namespace: testNamespace, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}, rules)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store.Run(ctx)
	waitFor(t, "the template cache is complete", store.Synced)

	for id := range contents {
		entry, ok := store.Get(id)
		if !ok || entry.Status != policy.StatusBlocked || !strings.HasPrefix(entry.Policy.Blocked, "env: ") {
			t.Fatalf("%s: entry %+v, %v, want blocked with a violation of env", id, entry.Status, entry.Policy.Blocked)
		}
		if _, ok := entry.Policy.Env["OPEN_TERMINAL_API_KEY"]; ok || entry.Policy.Env["TEAM"] != "blue" {
			t.Errorf("%s: the policy has a variable of the user: %v", id, entry.Policy.Env)
		}
		tp.set(id, entry.Policy, entry.Status)
		req := templateRef(id, templateUserAlice)
		if err := e.m.Start(context.Background(), req); !errors.Is(err, backend.ErrTemplateRules) {
			t.Errorf("%s: Start = %v, want ErrTemplateRules", id, err)
		}
		if _, err := e.m.Acquire(context.Background(), req); !errors.Is(err, backend.ErrTemplateRules) {
			t.Errorf("%s: Acquire = %v, want ErrTemplateRules", id, err)
		}
	}
	if len(e.pods()) != 0 || len(e.secrets()) != 0 || len(e.volumes()) != 0 {
		t.Errorf("objects after the refused starts: %d pods, %d Secrets, %d volumes", len(e.pods()), len(e.secrets()), len(e.volumes()))
	}
}

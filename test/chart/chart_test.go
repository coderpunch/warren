//go:build chart

// Package chart has the render tests of the Helm chart in deploy/helm/warren
// (docs/specs/02-helm-chart-and-image.md, section 7.2). Each test runs
// "helm template" and examines the exit status, the error text, and the
// objects. The tests need Helm 4. Run them with:
//
//	go test -tags chart ./test/chart/
package chart

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/yaml"

	"github.com/coderpunch/warren/internal/kube"
	"github.com/coderpunch/warren/internal/policy"
)

const (
	chartDir         = "../../deploy/helm/warren"
	release          = "warren"
	releaseNamespace = "warren-system"
	minimal          = "values/minimal.yaml"
	fullA            = "values/full-a.yaml"
	fullB            = "values/full-b.yaml"
)

// A unique part of the message of each fail condition of the chart.
const (
	msgNamespace = "sandboxNamespace.name is the release namespace"            // section 4.3
	msgKey       = "Set connectionKey.existingSecret.name"                     // section 4.5
	msgEnv       = "extraEnv has the variable WARREN_LOG_LEVEL"                // section 4.6
	msgN1        = "Set openWebUI.namespaceSelector and openWebUI.podSelector" // section 4.7, N1
	msgN2        = "has none of the keys podSelector, namespaceSelector, and ipBlock"
	msgN3        = "has a podSelector or a namespaceSelector with no entry"
	msgRBAC      = "policies has templates.enabled: true, and templates.rbac is false" // section 4.9
	// Helm starts each error of the schema with this text.
	msgSchema = "values don't meet the specifications of the schema"
)

// The two labels of the warren pod. Each object of the chart has them.
var podLabels = map[string]string{
	"app.kubernetes.io/name":     "warren",
	"app.kubernetes.io/instance": release,
}

// doc is one object of the output of "helm template".
type doc struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name      string            `json:"name"`
		Namespace string            `json:"namespace"`
		Labels    map[string]string `json:"labels"`
	} `json:"metadata"`
	raw []byte
}

var separator = regexp.MustCompile(`(?m)^---[ \t]*$`)

// render runs "helm template" for the chart in dir, with the release name
// warren in the namespace warren-system. It returns the objects, or the
// error text when Helm fails.
func render(t *testing.T, dir string, args ...string) ([]doc, string, bool) {
	t.Helper()
	return renderRelease(t, release, releaseNamespace, dir, args...)
}

// renderRelease is render with a release name and a release namespace.
func renderRelease(t *testing.T, name, namespace, dir string, args ...string) ([]doc, string, bool) {
	t.Helper()
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Fatalf("the render tests need the program helm (Helm 4): %v", err)
	}
	cmd := exec.Command(helm, append([]string{"template", name, dir, "--namespace", namespace}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("helm did not run: %v", err)
		}
		return nil, stderr.String(), false
	}
	var docs []doc
	for _, part := range separator.Split(stdout.String(), -1) {
		// A name, a namespace, or a label that is a number is an error here, as
		// in the Kubernetes API: refer to strict.
		var d doc
		data, err := yaml.YAMLToJSONStrict([]byte(part))
		if err == nil {
			err = json.Unmarshal(data, &d)
		}
		if err != nil {
			t.Fatalf("helm wrote an object that the Kubernetes API refuses: %v\n%s", err, part)
		}
		if d.Kind == "" {
			// A part with only comments.
			continue
		}
		d.raw = []byte(part)
		docs = append(docs, d)
	}
	return docs, "", true
}

// mustRender renders the chart of the repository and fails the test when
// Helm fails.
func mustRender(t *testing.T, args ...string) []doc {
	t.Helper()
	docs, errText, ok := render(t, chartDir, args...)
	if !ok {
		t.Fatalf("helm template %v failed: %s", args, errText)
	}
	return docs
}

// mustFail renders the chart of the repository and returns the error text.
// It fails the test when Helm succeeds.
func mustFail(t *testing.T, args ...string) string {
	t.Helper()
	_, errText, ok := render(t, chartDir, args...)
	if ok {
		t.Fatalf("helm template %v succeeded, want a failure", args)
	}
	return errText
}

// values writes a values file and returns the Helm arguments for it.
func values(t *testing.T, text string) []string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "values-*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return []string{"-f", f.Name()}
}

// args joins groups of Helm arguments.
func args(groups ...[]string) []string { return slices.Concat(groups...) }

// file gives the Helm arguments for a values file of test/chart/values.
func file(name string) []string { return []string{"-f", name} }

// find returns the objects of a kind.
func find(docs []doc, kind string) []doc {
	var out []doc
	for _, d := range docs {
		if d.Kind == kind {
			out = append(out, d)
		}
	}
	return out
}

// strict decodes an object as the Kubernetes API does. A field that the type
// does not have is an error, and also a number or a boolean where the type needs
// a text. The package yaml changes such a number into a text, thus a test with
// that package does not find a name with no quotes.
var strict = serializer.NewCodecFactory(scheme.Scheme, serializer.EnableStrict).UniversalDeserializer()

// decode decodes an object into its Go type.
func decode(raw []byte, into any) error {
	_, _, err := strict.Decode(raw, nil, into.(runtime.Object))
	return err
}

// object decodes the object of a kind and a name into its Go type, with the
// strict rules of the schema check.
func object[T any](t *testing.T, docs []doc, kind, name string) *T {
	t.Helper()
	for _, d := range docs {
		if d.Kind == kind && d.Metadata.Name == name {
			v := new(T)
			if err := decode(d.raw, v); err != nil {
				t.Fatalf("%s %s: %v", kind, name, err)
			}
			return v
		}
	}
	t.Fatalf("the output has no %s %q", kind, name)
	return nil
}

// The Go type and the API version of each kind that the chart can make. The
// ServiceMonitor has no Go type in the module (checkServiceMonitor).
var kinds = map[string]struct {
	apiVersion string
	new        func() any
}{
	"ServiceAccount": {"v1", func() any { return &corev1.ServiceAccount{} }},
	"Role":           {"rbac.authorization.k8s.io/v1", func() any { return &rbacv1.Role{} }},
	"RoleBinding":    {"rbac.authorization.k8s.io/v1", func() any { return &rbacv1.RoleBinding{} }},
	"Namespace":      {"v1", func() any { return &corev1.Namespace{} }},
	"ConfigMap":      {"v1", func() any { return &corev1.ConfigMap{} }},
	"Deployment":     {"apps/v1", func() any { return &appsv1.Deployment{} }},
	"Service":        {"v1", func() any { return &corev1.Service{} }},
	"NetworkPolicy":  {"networking.k8s.io/v1", func() any { return &networkingv1.NetworkPolicy{} }},
	"ServiceMonitor": {"monitoring.coreos.com/v1", nil},
}

// checkSchema decodes each object into the Go type of k8s.io/api for its
// kind. A field that the type does not have, a value with a wrong type, and
// a kind that the chart must not make fail the test. Each object must also
// have the two pod labels.
func checkSchema(t *testing.T, docs []doc) {
	t.Helper()
	for _, d := range docs {
		k, ok := kinds[d.Kind]
		if !ok {
			t.Errorf("%s %s: the chart must not make this kind", d.Kind, d.Metadata.Name)
			continue
		}
		if d.APIVersion != k.apiVersion {
			t.Errorf("%s %s: apiVersion %q, want %q", d.Kind, d.Metadata.Name, d.APIVersion, k.apiVersion)
		}
		if k.new == nil {
			checkServiceMonitor(t, docs, d)
		} else if err := decode(d.raw, k.new()); err != nil {
			t.Errorf("%s %s: %v", d.Kind, d.Metadata.Name, err)
		}
		for key, value := range podLabels {
			if d.Metadata.Labels[key] != value {
				t.Errorf("%s %s: the label %s is %q, want %q", d.Kind, d.Metadata.Name, key, d.Metadata.Labels[key], value)
			}
		}
	}
}

// checkServiceMonitor examines the ServiceMonitor as a map: its selector
// selects the metrics Service and no other Service, and its one endpoint has
// the port "metrics" and the path /metrics.
func checkServiceMonitor(t *testing.T, docs []doc, d doc) {
	t.Helper()
	var m struct {
		Spec struct {
			Selector  metav1.LabelSelector `json:"selector"`
			Endpoints []map[string]any     `json:"endpoints"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(d.raw, &m); err != nil {
		t.Errorf("ServiceMonitor: %v", err)
		return
	}
	if len(m.Spec.Selector.MatchLabels) == 0 || len(m.Spec.Selector.MatchExpressions) != 0 {
		t.Errorf("ServiceMonitor: the selector %+v must have only matchLabels", m.Spec.Selector)
	}
	for _, s := range find(docs, "Service") {
		selected := true
		for key, value := range m.Spec.Selector.MatchLabels {
			if s.Metadata.Labels[key] != value {
				selected = false
			}
		}
		if want := s.Metadata.Name == release+"-metrics"; selected != want {
			t.Errorf("ServiceMonitor: the selector selects the Service %s: %v, want %v", s.Metadata.Name, selected, want)
		}
	}
	want := []map[string]any{{"port": "metrics", "path": "/metrics"}}
	if !reflect.DeepEqual(m.Spec.Endpoints, want) {
		t.Errorf("ServiceMonitor: endpoints %v, want %v", m.Spec.Endpoints, want)
	}
}

// key identifies an object of the output.
type key struct{ kind, namespace, name string }

func keys(docs []doc) map[key]bool {
	out := map[key]bool{}
	for _, d := range docs {
		out[key{d.Kind, d.Metadata.Namespace, d.Metadata.Name}] = true
	}
	return out
}

// container returns the warren container of the Deployment.
func container(t *testing.T, docs []doc) (*appsv1.Deployment, corev1.Container) {
	t.Helper()
	dep := object[appsv1.Deployment](t, docs, "Deployment", release)
	if n := len(dep.Spec.Template.Spec.Containers); n != 1 {
		t.Fatalf("the pod has %d containers, want 1", n)
	}
	return dep, dep.Spec.Template.Spec.Containers[0]
}

// env returns the variables of the warren container by name. A name that
// occurs two times fails the test.
func env(t *testing.T, docs []doc) map[string]corev1.EnvVar {
	t.Helper()
	_, c := container(t, docs)
	out := map[string]corev1.EnvVar{}
	for _, e := range c.Env {
		if _, ok := out[e.Name]; ok {
			t.Errorf("the variable %s occurs two times", e.Name)
		}
		out[e.Name] = e
	}
	return out
}

// RT1: the default values alone fail with the message of section 4.5. With
// only the name of a key Secret, the render fails with the message of N1.
func TestRT1DefaultValuesFail(t *testing.T) {
	t.Parallel()
	if got := mustFail(t); !strings.Contains(got, msgKey) || !strings.Contains(got, "kubectl -n warren-system create secret generic warren-key") {
		t.Errorf("default values: error %q, want the message of section 4.5 with the command", got)
	}
	if got := mustFail(t, "--set", "connectionKey.existingSecret.name=warren-key"); !strings.Contains(got, msgN1) {
		t.Errorf("only a key Secret: error %q, want the message of N1", got)
	}
}

// RT2: the minimum values give the objects of section 4.1, and no other
// object.
func TestRT2MinimalValues(t *testing.T) {
	t.Parallel()
	docs := mustRender(t, file(minimal)...)
	checkSchema(t, docs)
	want := map[key]bool{
		{"ServiceAccount", releaseNamespace, "warren"}:     true,
		{"Role", "warren-sandboxes", "warren"}:             true,
		{"RoleBinding", "warren-sandboxes", "warren"}:      true,
		{"Role", releaseNamespace, "warren-self"}:          true,
		{"RoleBinding", releaseNamespace, "warren-self"}:   true,
		{"Namespace", "", "warren-sandboxes"}:              true,
		{"ConfigMap", releaseNamespace, "warren-policies"}: true,
		{"Deployment", releaseNamespace, "warren"}:         true,
		{"Service", releaseNamespace, "warren"}:            true,
		{"NetworkPolicy", releaseNamespace, "warren"}:      true,
	}
	if got := keys(docs); !maps.Equal(got, want) || len(docs) != len(want) {
		t.Errorf("objects %v, want %v", got, want)
	}

	sa := object[corev1.ServiceAccount](t, docs, "ServiceAccount", "warren")
	if sa.AutomountServiceAccountToken == nil || !*sa.AutomountServiceAccountToken {
		t.Error("the ServiceAccount must have automountServiceAccountToken: true")
	}
	for _, name := range []string{"warren", "warren-self"} {
		rb := object[rbacv1.RoleBinding](t, docs, "RoleBinding", name)
		wantRef := rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: name}
		wantSubjects := []rbacv1.Subject{{Kind: "ServiceAccount", Name: "warren", Namespace: releaseNamespace}}
		if rb.RoleRef != wantRef || !reflect.DeepEqual(rb.Subjects, wantSubjects) {
			t.Errorf("RoleBinding %s: %+v %+v", name, rb.RoleRef, rb.Subjects)
		}
	}
	ns := object[corev1.Namespace](t, docs, "Namespace", "warren-sandboxes")
	if ns.Labels["pod-security.kubernetes.io/enforce"] != "restricted" || ns.Labels["pod-security.kubernetes.io/enforce-version"] != "latest" {
		t.Errorf("Namespace: labels %v, want the labels of the Pod Security admission", ns.Labels)
	}
	if ns.Annotations["helm.sh/resource-policy"] != "keep" {
		t.Errorf("Namespace: annotations %v, want helm.sh/resource-policy: keep", ns.Annotations)
	}
	svc := object[corev1.Service](t, docs, "Service", "warren")
	wantPorts := []corev1.ServicePort{{Name: "http", Port: 8080, TargetPort: intstr.FromString("http"), Protocol: corev1.ProtocolTCP}}
	if svc.Spec.Type != corev1.ServiceTypeClusterIP || !reflect.DeepEqual(svc.Spec.Ports, wantPorts) || !maps.Equal(svc.Spec.Selector, podLabels) {
		t.Errorf("Service: %+v, want ClusterIP with only port 8080", svc.Spec)
	}
	_, c := container(t, docs)
	if want := "ghcr.io/coderpunch/warren:0.0.0-dev"; c.Image != want {
		t.Errorf("image %q, want %q", c.Image, want)
	}
}

// valueNames returns the names of the values in a values file. A map with
// keys is not a value, but its keys are. The values that accept all content
// are names of their own.
func valueNames(prefix string, m map[string]any, out map[string]bool) {
	for k, v := range m {
		name := k
		if prefix != "" {
			name = prefix + "." + k
		}
		sub, ok := v.(map[string]any)
		if ok && len(sub) > 0 && name != "policies" && name != "resources" {
			valueNames(name, sub, out)
			continue
		}
		out[name] = true
	}
}

// hasValue reports if a values file sets the value with a name.
func hasValue(m map[string]any, name string) bool {
	var v any = m
	for _, part := range strings.Split(name, ".") {
		sub, ok := v.(map[string]any)
		if !ok {
			return false
		}
		if v, ok = sub[part]; !ok {
			return false
		}
	}
	return true
}

func readValues(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := yaml.Unmarshal(data, &m); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return m
}

// RT3: the two full values files render, and together they set each value
// of the chart.
func TestRT3FullValues(t *testing.T) {
	t.Parallel()
	a := mustRender(t, file(fullA)...)
	checkSchema(t, a)
	for _, k := range []key{{"Service", releaseNamespace, "warren-metrics"}, {"ServiceMonitor", releaseNamespace, "warren-metrics"}} {
		if !keys(a)[k] {
			t.Errorf("full-a.yaml: the output has no %v", k)
		}
	}
	metrics := object[corev1.Service](t, a, "Service", "warren-metrics")
	wantPorts := []corev1.ServicePort{{Name: "metrics", Port: 9090, TargetPort: intstr.FromString("metrics"), Protocol: corev1.ProtocolTCP}}
	if metrics.Spec.Type != corev1.ServiceTypeClusterIP || !reflect.DeepEqual(metrics.Spec.Ports, wantPorts) {
		t.Errorf("metrics Service: %+v, want ClusterIP with only port 9090", metrics.Spec)
	}

	b := mustRender(t, file(fullB)...)
	checkSchema(t, b)
	for _, kind := range []string{"Namespace", "ConfigMap", "NetworkPolicy", "ServiceMonitor"} {
		if len(find(b, kind)) != 0 {
			t.Errorf("full-b.yaml: the output has a %s", kind)
		}
	}
	if role := object[rbacv1.Role](t, b, "Role", "warren"); role.Namespace != "sandboxes" {
		t.Errorf("full-b.yaml: the Role warren is in the namespace %q, want sandboxes", role.Namespace)
	}

	names := map[string]bool{}
	valueNames("", readValues(t, filepath.Join(chartDir, "values.yaml")), names)
	fa, fb := readValues(t, fullA), readValues(t, fullB)
	for name := range names {
		if !hasValue(fa, name) && !hasValue(fb, name) {
			t.Errorf("full-a.yaml and full-b.yaml do not set the value %s", name)
		}
	}
	if len(names) < 40 {
		t.Errorf("values.yaml has only %d value names: %v", len(names), names)
	}
}

// RT4: each fail condition fails the render with its message, also with
// the Helm flag --skip-schema-validation.
func TestRT4FailConditions(t *testing.T) {
	t.Parallel()
	keyOnly := "connectionKey: {existingSecret: {name: warren-key}}\n"
	podSel := "podSelector: {matchLabels: {app: open-webui}}"
	nsSel := "namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: open-webui}}"
	cases := []struct {
		name string
		args []string
		msg  string
	}{
		{"sandbox namespace is the release namespace", args(file(minimal), []string{"--set", "sandboxNamespace.name=" + releaseNamespace}), msgNamespace},
		{"no key Secret", args(file(minimal), values(t, `connectionKey: {existingSecret: {name: ""}}`)), msgKey},
		{"extraEnv with a variable of the chart", args(file(minimal), values(t, "extraEnv: [{name: WARREN_LOG_LEVEL, value: debug}]")), msgEnv},
		{"N1 no selector", values(t, keyOnly), msgN1},
		{"N1 only the pod selector", values(t, keyOnly+"openWebUI: {"+podSel+"}"), msgN1},
		{"N1 only the namespace selector", values(t, keyOnly+"openWebUI: {"+nsSel+"}"), msgN1},
		{"N1 empty matchLabels", values(t, keyOnly+"openWebUI: {namespaceSelector: {matchLabels: {}}, "+podSel+"}"), msgN1},
		{"N1 empty matchExpressions", values(t, keyOnly+"openWebUI: {"+nsSel+", podSelector: {matchExpressions: []}}"), msgN1},
		{"N2 empty peer", args(file(minimal), values(t, "metrics: {allowFrom: [{}]}")), msgN2},
		{"N3 empty pod selector", args(file(minimal), values(t, "metrics: {allowFrom: [{podSelector: {}}]}")), msgN3},
		{"N3 empty namespace selector", args(file(minimal), values(t, "metrics: {allowFrom: [{namespaceSelector: {matchLabels: {}}}]}")), msgN3},
		{"user templates with no permission", args(file(minimal), values(t, "policies: {templates: {enabled: true}, policies: [{id: a, name: A, scope: user}]}\ntemplates: {rbac: false}")), msgRBAC},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := mustFail(t, c.args...)
			if !strings.Contains(got, c.msg) {
				t.Errorf("error %q, want the message %q", got, c.msg)
			}
			if skipped := mustFail(t, append(c.args, "--skip-schema-validation")...); skipped != got {
				t.Errorf("with --skip-schema-validation: error %q, want %q", skipped, got)
			}
		})
	}
	// With no network policy, the chart examines none of N1 to N3.
	mustRender(t, args(values(t, keyOnly+"networkPolicy: {enabled: false}\nmetrics: {allowFrom: [{}]}"))...)
}

// checkIngress examines the rules that each render of the network policy
// must obey.
func checkIngress(t *testing.T, np *networkingv1.NetworkPolicy, raw []byte) {
	t.Helper()
	if !reflect.DeepEqual(np.Spec.PolicyTypes, []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}) {
		t.Errorf("policyTypes %v, want exactly [Ingress]", np.Spec.PolicyTypes)
	}
	var m struct {
		Spec map[string]any `json:"spec"`
	}
	if err := yaml.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Spec["egress"]; ok {
		t.Error("the NetworkPolicy has the field egress")
	}
	if !maps.Equal(np.Spec.PodSelector.MatchLabels, podLabels) || len(np.Spec.PodSelector.MatchExpressions) != 0 {
		t.Errorf("podSelector %+v, want the two pod labels", np.Spec.PodSelector)
	}
	for i, rule := range np.Spec.Ingress {
		if len(rule.From) == 0 {
			t.Errorf("ingress rule %d has an empty or absent from", i)
		}
	}
}

func port(n int) []networkingv1.NetworkPolicyPort {
	tcp := corev1.ProtocolTCP
	p := intstr.FromInt32(int32(n))
	return []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &p}}
}

func networkPolicy(t *testing.T, docs []doc) (*networkingv1.NetworkPolicy, []byte) {
	t.Helper()
	np := object[networkingv1.NetworkPolicy](t, docs, "NetworkPolicy", release)
	return np, find(docs, "NetworkPolicy")[0].raw
}

// RT5: the network policy of warren.
func TestRT5NetworkPolicy(t *testing.T) {
	t.Parallel()
	openWebUI := networkingv1.NetworkPolicyPeer{
		NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "open-webui"}},
		PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": "open-webui"}},
	}
	rule8080 := networkingv1.NetworkPolicyIngressRule{Ports: port(8080), From: []networkingv1.NetworkPolicyPeer{openWebUI}}

	np, raw := networkPolicy(t, mustRender(t, file(minimal)...))
	checkIngress(t, np, raw)
	if !reflect.DeepEqual(np.Spec.Ingress, []networkingv1.NetworkPolicyIngressRule{rule8080}) {
		t.Errorf("minimal: ingress %+v, want only the rule for port 8080", np.Spec.Ingress)
	}

	allowFrom := `
metrics:
  allowFrom:
    - namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: monitoring}}
      podSelector: {matchExpressions: [{key: app, operator: In, values: [prometheus]}]}
    - ipBlock: {cidr: 192.0.2.0/24}
`
	np, raw = networkPolicy(t, mustRender(t, args(file(minimal), values(t, allowFrom))...))
	checkIngress(t, np, raw)
	peers := []networkingv1.NetworkPolicyPeer{
		{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "monitoring"}},
			PodSelector: &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{
				{Key: "app", Operator: metav1.LabelSelectorOpIn, Values: []string{"prometheus"}},
			}},
		},
		{IPBlock: &networkingv1.IPBlock{CIDR: "192.0.2.0/24"}},
	}
	want := []networkingv1.NetworkPolicyIngressRule{rule8080, {Ports: port(9090), From: peers}}
	if !reflect.DeepEqual(np.Spec.Ingress, want) {
		t.Errorf("with metrics.allowFrom: ingress %+v, want %+v", np.Spec.Ingress, want)
	}

	docs := mustRender(t, args(file(minimal), []string{"--set", "networkPolicy.enabled=false"})...)
	if len(find(docs, "NetworkPolicy")) != 0 {
		t.Error("networkPolicy.enabled false: the output has a NetworkPolicy")
	}
}

var limitVariables = []string{
	"WARREN_IDLE_TIMEOUT", "WARREN_MAX_LIFETIME", "WARREN_START_TIMEOUT", "WARREN_VOLUME_DELETE_DELAY",
	"WARREN_MAX_SANDBOXES_PER_USER", "WARREN_MAX_SANDBOXES", "WARREN_MAX_VOLUMES_PER_USER", "WARREN_MAX_VOLUMES",
}

// RT6: 0 is a value, and null is the default of the binary. With
// --skip-schema-validation, the chart writes a count that is not a whole
// number as text, so that the binary refuses it. It does not write 0, which
// the binary reads as "no limit". A map that is null gives the defaults.
func TestRT6LimitValues(t *testing.T) {
	t.Parallel()
	cases := []struct {
		args          []string
		variable, val string
	}{
		{values(t, "limits: {maxSandboxesPerUser: 0}"), "WARREN_MAX_SANDBOXES_PER_USER", "0"},
		{[]string{"--set", "limits.maxSandboxesPerUser=0"}, "WARREN_MAX_SANDBOXES_PER_USER", "0"},
		{values(t, "limits: {maxVolumesPerUser: 0}"), "WARREN_MAX_VOLUMES_PER_USER", "0"},
		{values(t, "limits: {volumeDeleteDelay: 0}"), "WARREN_VOLUME_DELETE_DELAY", "0"},
		{values(t, "limits: {idleTimeout: 0}"), "WARREN_IDLE_TIMEOUT", "0"},
		{values(t, `limits: {idleTimeout: "0"}`), "WARREN_IDLE_TIMEOUT", "0"},
		{values(t, "limits: {maxLifetime: 0}"), "WARREN_MAX_LIFETIME", "0"},
		{values(t, "limits: {maxVolumes: 1000000}"), "WARREN_MAX_VOLUMES", "1000000"},
		{[]string{"--set", "limits.maxVolumes=1000000"}, "WARREN_MAX_VOLUMES", "1000000"},
		{values(t, "limits: {maxVolumes: 2147483647}"), "WARREN_MAX_VOLUMES", "2147483647"},
		{[]string{"--skip-schema-validation", "--set-string", "limits.maxSandboxesPerUser=abc"}, "WARREN_MAX_SANDBOXES_PER_USER", "abc"},
		{[]string{"--skip-schema-validation", "--set", "limits.maxSandboxesPerUser=2.5"}, "WARREN_MAX_SANDBOXES_PER_USER", "2.5"},
		{[]string{"--skip-schema-validation", "--set", "limits.maxSandboxesPerUser=true"}, "WARREN_MAX_SANDBOXES_PER_USER", "true"},
		{args(values(t, "limits: {maxSandboxes: 2.5}"), []string{"--skip-schema-validation"}), "WARREN_MAX_SANDBOXES", "2.5"},
		{args(values(t, "limits: {maxVolumes: 10000000000000000000}"), []string{"--skip-schema-validation"}), "WARREN_MAX_VOLUMES", "1e+19"},
		{args(values(t, "network: {dnsPorts: [53, 53.5]}"), []string{"--skip-schema-validation"}), "WARREN_DNS_PORTS", "53,53.5"},
	}
	for _, c := range cases {
		vars := env(t, mustRender(t, args(file(minimal), c.args)...))
		if v, ok := vars[c.variable]; !ok || v.Value != c.val {
			t.Errorf("%v: %s = %+v, want %q", c.args, c.variable, v, c.val)
		}
	}
	vars := env(t, mustRender(t, file(minimal)...))
	for _, name := range limitVariables {
		if _, ok := vars[name]; ok {
			t.Errorf("no limits value: the variable %s is present", name)
		}
	}
	for _, text := range []string{"limits: null", "network: null", "metrics: null"} {
		docs := mustRender(t, args(file(minimal), values(t, text))...)
		checkSchema(t, docs)
		for name := range env(t, docs) {
			if slices.Contains(limitVariables, name) || strings.HasPrefix(name, "WARREN_DNS_") || strings.HasPrefix(name, "WARREN_EGRESS_") || name == "WARREN_ACCEPTED_NETWORK_POLICIES" {
				t.Errorf("%s: the variable %s is present", text, name)
			}
		}
		if len(find(docs, "ServiceMonitor")) != 0 || len(find(docs, "Service")) != 1 {
			t.Errorf("%s: the output has a metrics object", text)
		}
	}
}

// RT7: the schema refuses a wrong time, a time with no unit, a start time of
// 0 in each form, a count or a port that int64 cannot hold, and an unknown
// value name.
func TestRT7SchemaRefusals(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"limits: {idleTimeout: 7d}",
		"limits: {idleTimeout: 90}",
		"limits: {startTimeout: 0}",
		`limits: {startTimeout: "0"}`,
		"limits: {startTimeout: 0s}",
		"limits: {startTimeout: 0ms}",
		"limits: {startTimeout: 0.0h}",
		"limits: {startTimeout: 0m0s}",
		"limits: {maxVolumes: 2147483648}",
		"network: {dnsPorts: [2147483648]}",
		"unknownValue: 1",
		"limits: {unknownLimit: 1}",
		"limits: {maxSandboxes: -1}",
	} {
		if got := mustFail(t, args(file(minimal), values(t, text))...); !strings.Contains(got, msgSchema) {
			t.Errorf("%s: error %q, want an error of the schema", text, got)
		}
	}
}

// RT8: lists and maps of the network values.
func TestRT8NetworkValues(t *testing.T) {
	t.Parallel()
	text := `
network:
  egressBlockedCIDRs: [198.51.100.0/24, 203.0.113.7/32]
  dnsPorts: [53, 5353]
  dnsPodLabels: {zeta: z, alpha: a}
`
	vars := env(t, mustRender(t, args(file(minimal), values(t, text))...))
	want := map[string]string{
		"WARREN_EGRESS_BLOCKED_CIDRS": "198.51.100.0/24,203.0.113.7/32",
		"WARREN_DNS_PORTS":            "53,5353",
		"WARREN_DNS_POD_LABELS":       "alpha=a,zeta=z",
	}
	for name, value := range want {
		if vars[name].Value != value {
			t.Errorf("%s = %q, want %q", name, vars[name].Value, value)
		}
	}
	empty := "network: {egressBlockedCIDRs: [], dnsCIDRs: [], acceptedNetworkPolicies: [], dnsPorts: [], dnsPodLabels: {}}"
	vars = env(t, mustRender(t, args(file(minimal), values(t, empty))...))
	for _, name := range []string{"WARREN_EGRESS_BLOCKED_CIDRS", "WARREN_DNS_CIDRS", "WARREN_ACCEPTED_NETWORK_POLICIES", "WARREN_DNS_PORTS", "WARREN_DNS_POD_LABELS", "WARREN_DNS_NAMESPACE"} {
		if _, ok := vars[name]; ok {
			t.Errorf("empty lists: the variable %s is present", name)
		}
	}
}

// RT9: existingPolicyConfigMap has priority over policies, and the four
// rules of the image reference.
func TestRT9PairsOfValues(t *testing.T) {
	t.Parallel()
	docs := mustRender(t, args(file(minimal), values(t, "existingPolicyConfigMap: site-policies\npolicies: {policies: [{id: other, name: Other, scope: chat}]}"))...)
	if len(find(docs, "ConfigMap")) != 0 {
		t.Error("existingPolicyConfigMap: the output has a ConfigMap")
	}
	dep, _ := container(t, docs)
	found := false
	for _, v := range dep.Spec.Template.Spec.Volumes {
		if v.Name == "policies" {
			found = v.ConfigMap != nil && v.ConfigMap.Name == "site-policies"
		}
	}
	if !found {
		t.Errorf("the volume policies does not name the ConfigMap site-policies: %+v", dep.Spec.Template.Spec.Volumes)
	}

	// A copy of the chart with the image digest of a release.
	const releaseDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	const valueDigest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	released := filepath.Join(t.TempDir(), "warren")
	if err := os.CopyFS(released, os.DirFS(chartDir)); err != nil {
		t.Fatal(err)
	}
	chartFile := filepath.Join(released, "Chart.yaml")
	data, err := os.ReadFile(chartFile)
	if err != nil {
		t.Fatal(err)
	}
	const empty = `warren.coderpunch.io/image-digest: ""`
	if !bytes.Contains(data, []byte(empty)) {
		t.Fatalf("Chart.yaml does not have the line %s", empty)
	}
	data = bytes.Replace(data, []byte(empty), []byte("warren.coderpunch.io/image-digest: "+releaseDigest), 1)
	if err := os.WriteFile(chartFile, data, 0o644); err != nil {
		t.Fatal(err)
	}
	image := func(dir string, extra ...string) string {
		t.Helper()
		docs, errText, ok := render(t, dir, args(file(minimal), extra)...)
		if !ok {
			t.Fatalf("helm template failed: %s", errText)
		}
		_, c := container(t, docs)
		return c.Image
	}
	cases := []struct {
		dir   string
		extra []string
		want  string
	}{
		{released, []string{"--set", "image.digest=" + valueDigest, "--set", "image.tag=9.9.9"}, "ghcr.io/coderpunch/warren@" + valueDigest},
		{released, []string{"--set", "image.tag=9.9.9"}, "ghcr.io/coderpunch/warren:9.9.9"},
		{released, nil, "ghcr.io/coderpunch/warren@" + releaseDigest},
		{chartDir, nil, "ghcr.io/coderpunch/warren:0.0.0-dev"},
		{released, []string{"--set", "image.repository=mirror.example/warren"}, "mirror.example/warren@" + releaseDigest},
	}
	for _, c := range cases {
		if got := image(c.dir, c.extra...); got != c.want {
			t.Errorf("%v: image %q, want %q", c.extra, got, c.want)
		}
	}
	if got := mustFail(t, args(file(minimal), []string{"--set", "image.digest=abc"})...); !strings.Contains(got, msgSchema) {
		t.Errorf("image.digest abc: error %q, want an error of the schema", got)
	}
}

// item is one permission of a Role: an API group, a resource, and a verb.
type item struct{ group, resource, verb string }

// items returns the permissions of the rules of a Role.
func items(t *testing.T, rules []rbacv1.PolicyRule) map[item]bool {
	t.Helper()
	out := map[item]bool{}
	for _, r := range rules {
		if len(r.ResourceNames) != 0 || len(r.NonResourceURLs) != 0 {
			t.Errorf("rule %+v has resourceNames or nonResourceURLs", r)
		}
		for _, g := range r.APIGroups {
			for _, res := range r.Resources {
				for _, v := range r.Verbs {
					out[item{g, res, v}] = true
				}
			}
		}
	}
	return out
}

// checkRole compares the permissions of the Role warren with
// kube.RequiredPermissions(templates).
func checkRole(t *testing.T, docs []doc, templates bool) {
	t.Helper()
	required := items(t, kube.RequiredPermissions(templates))
	role := object[rbacv1.Role](t, docs, "Role", "warren")
	got := items(t, role.Rules)
	for i := range got {
		if !required[i] {
			t.Errorf("Role warren: the permission %v is not in kube.RequiredPermissions(%v)", i, templates)
		}
	}
	for i := range required {
		if !got[i] {
			t.Errorf("Role warren: the permission %v of kube.RequiredPermissions(%v) is absent", i, templates)
		}
	}
}

// RT10: the Role and the Deployment.
func TestRT10RoleAndDeployment(t *testing.T) {
	t.Parallel()

	for _, name := range []string{minimal, fullA} {
		t.Run(filepath.Base(name), func(t *testing.T) {
			t.Parallel()
			docs := mustRender(t, file(name)...)
			checkRole(t, docs, false)
			self := object[rbacv1.Role](t, docs, "Role", "warren-self")
			wantSelf := []rbacv1.PolicyRule{
				{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get"}},
				{APIGroups: []string{""}, Resources: []string{"namespaces"}, ResourceNames: []string{releaseNamespace}, Verbs: []string{"get"}},
			}
			if !reflect.DeepEqual(self.Rules, wantSelf) {
				t.Errorf("Role warren-self: rules %+v, want only get on pods, and get on the release namespace", self.Rules)
			}
			checkDeployment(t, docs, name == fullA)
		})
	}
}

func checkDeployment(t *testing.T, docs []doc, full bool) {
	t.Helper()
	dep, c := container(t, docs)
	spec := dep.Spec
	if spec.Replicas == nil || *spec.Replicas != 1 {
		t.Errorf("replicas %v, want 1", spec.Replicas)
	}
	one, zero := intstr.FromInt32(1), intstr.FromInt32(0)
	wantStrategy := appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType, RollingUpdate: &appsv1.RollingUpdateDeployment{MaxSurge: &one, MaxUnavailable: &zero}}
	if !reflect.DeepEqual(spec.Strategy, wantStrategy) {
		t.Errorf("strategy %+v, want RollingUpdate with maxSurge 1 and maxUnavailable 0", spec.Strategy)
	}
	if spec.ProgressDeadlineSeconds == nil || *spec.ProgressDeadlineSeconds != 600 {
		t.Errorf("progressDeadlineSeconds %v, want 600", spec.ProgressDeadlineSeconds)
	}
	pod := spec.Template.Spec
	if pod.TerminationGracePeriodSeconds == nil || *pod.TerminationGracePeriodSeconds != 60 {
		t.Errorf("terminationGracePeriodSeconds %v, want 60", pod.TerminationGracePeriodSeconds)
	}
	if !maps.Equal(spec.Selector.MatchLabels, podLabels) || !maps.Equal(spec.Template.Labels, podLabels) {
		t.Errorf("selector %v and pod labels %v, want %v", spec.Selector.MatchLabels, spec.Template.Labels, podLabels)
	}
	if pod.ServiceAccountName != "warren" {
		t.Errorf("serviceAccountName %q, want warren", pod.ServiceAccountName)
	}
	if c.ImagePullPolicy != "" {
		t.Errorf("imagePullPolicy %q, want no value", c.ImagePullPolicy)
	}

	probe := func(path string, period, failures int32) *corev1.Probe {
		return &corev1.Probe{
			ProbeHandler:  corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: path, Port: intstr.FromInt32(9090)}},
			PeriodSeconds: period, TimeoutSeconds: 2, FailureThreshold: failures,
		}
	}
	for _, p := range []struct {
		name      string
		got, want *corev1.Probe
	}{
		{"startup", c.StartupProbe, probe("/healthz", 2, 60)},
		{"readiness", c.ReadinessProbe, probe("/readyz", 5, 2)},
		{"liveness", c.LivenessProbe, probe("/healthz", 10, 3)},
	} {
		if !reflect.DeepEqual(p.got, p.want) {
			t.Errorf("%s probe %+v, want %+v", p.name, p.got, p.want)
		}
	}

	sc := c.SecurityContext
	if sc == nil || sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot || sc.RunAsUser == nil || *sc.RunAsUser != 65532 ||
		sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation ||
		sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem ||
		sc.Capabilities == nil || !reflect.DeepEqual(sc.Capabilities.Drop, []corev1.Capability{"ALL"}) || len(sc.Capabilities.Add) != 0 ||
		sc.SeccompProfile == nil || sc.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault || sc.Privileged != nil {
		t.Errorf("security context %+v, want not root (65532), no privilege escalation, no capabilities, a read-only root file system, and RuntimeDefault", sc)
	}

	keyFile := "/etc/warren/key/key"
	if full {
		keyFile = "/etc/warren/key/keys.txt"
	}
	vars := env(t, docs)
	want := map[string]string{
		"WARREN_POD_LABELS":        "app.kubernetes.io/name=warren,app.kubernetes.io/instance=warren",
		"WARREN_SANDBOX_NAMESPACE": "warren-sandboxes",
		"WARREN_API_KEY_FILE":      keyFile,
		"WARREN_POLICY_FILE":       "/etc/warren/policies/policies.yaml",
	}
	if full {
		want["WARREN_TLS_CERT_FILE"] = "/etc/warren/tls/tls.crt"
		want["WARREN_TLS_KEY_FILE"] = "/etc/warren/tls/tls.key"
	}
	for name, value := range want {
		if v, ok := vars[name]; !ok || v.Value != value {
			t.Errorf("%s = %+v, want %q", name, v, value)
		}
	}
	if !full {
		for _, name := range []string{"WARREN_TLS_CERT_FILE", "WARREN_TLS_KEY_FILE"} {
			if _, ok := vars[name]; ok {
				t.Errorf("no TLS Secret: the variable %s is present", name)
			}
		}
	}
	podName := vars["WARREN_POD_NAME"]
	if podName.ValueFrom == nil || podName.ValueFrom.FieldRef == nil || podName.ValueFrom.FieldRef.FieldPath != "metadata.name" {
		t.Errorf("WARREN_POD_NAME = %+v, want the field metadata.name", podName)
	}

	mounts := map[string]corev1.VolumeMount{}
	for _, m := range c.VolumeMounts {
		if m.SubPath != "" || m.SubPathExpr != "" {
			t.Errorf("the mount %s has subPath", m.Name)
		}
		mounts[m.Name] = m
	}
	volumes := map[string]corev1.Volume{}
	for _, v := range pod.Volumes {
		volumes[v.Name] = v
	}
	wantMounts := map[string]string{"key": "/etc/warren/key", "policies": "/etc/warren/policies"}
	if full {
		wantMounts["tls"] = "/etc/warren/tls"
		wantMounts["openapi"] = "/etc/warren/openapi"
	}
	if len(mounts) != len(wantMounts) || len(volumes) != len(wantMounts) {
		t.Errorf("mounts %v and volumes %v, want %v", mounts, volumes, wantMounts)
	}
	for name, path := range wantMounts {
		if m, ok := mounts[name]; !ok || m.MountPath != path || !m.ReadOnly {
			t.Errorf("mount %s = %+v, want %s, read-only", name, m, path)
		}
		if _, ok := volumes[name]; !ok {
			t.Errorf("the pod has no volume %s", name)
		}
	}
	if s := volumes["key"].Secret; s == nil || s.SecretName != "warren-key" || len(s.Items) != 0 {
		t.Errorf("volume key %+v, want the complete Secret warren-key", volumes["key"])
	}
	if full {
		if s := volumes["tls"].Secret; s == nil || s.SecretName != "warren-tls" {
			t.Errorf("volume tls %+v, want the Secret warren-tls", volumes["tls"])
		}
		if cm := volumes["openapi"].ConfigMap; cm == nil || cm.Name != "warren-openapi" {
			t.Errorf("volume openapi %+v, want the ConfigMap warren-openapi", volumes["openapi"])
		}
		if !slices.Contains(c.Args, "--openapi-file=/etc/warren/openapi/openapi.json") {
			t.Errorf("args %v, want the item of extraArgs", c.Args)
		}
	}
}

// RT11: the pod has no checksum annotation for the policy file.
func TestRT11NoChecksumAnnotation(t *testing.T) {
	t.Parallel()
	one := mustRender(t, args(file(minimal), values(t, "policies: {policies: [{id: one, name: One, scope: user}]}"))...)
	two := mustRender(t, args(file(minimal), values(t, "policies: {policies: [{id: two, name: Two, scope: chat}]}"))...)
	a, _ := container(t, one)
	b, _ := container(t, two)
	if !reflect.DeepEqual(a.Spec.Template, b.Spec.Template) {
		t.Errorf("the pod template changes with the policies:\n%+v\n%+v", a.Spec.Template, b.Spec.Template)
	}
	ca := object[corev1.ConfigMap](t, one, "ConfigMap", "warren-policies")
	cb := object[corev1.ConfigMap](t, two, "ConfigMap", "warren-policies")
	if ca.Data["policies.yaml"] == cb.Data["policies.yaml"] {
		t.Error("the two policy files are the same")
	}
}

// annotationUserTemplates is the pod annotation with the switch of the user
// templates (section 4.9).
const annotationUserTemplates = "warren.coderpunch.io/user-templates"

// RT12: the permission and the restart for the user templates. The six rows
// of the table of section 4.9: the Role rule, the pod annotation, and the
// failure. A change of the switch changes the pod template. A change of a
// different key of policies does not.
func TestRT12UserTemplates(t *testing.T) {
	t.Parallel()
	on := "policies: {templates: {enabled: true}, policies: [{id: a, name: A, scope: user}]}\n"
	off := "policies: {templates: {enabled: false}, policies: [{id: a, name: A, scope: user}]}\n"
	absent := "policies: {policies: [{id: a, name: A, scope: user}]}\n"
	existing := "existingPolicyConfigMap: site-policies\n"
	cases := []struct {
		name       string
		values     string
		rule       bool
		annotation string
	}{
		{"chart file and switch true and rbac null", on, true, "true"},
		{"chart file and switch true and rbac true", on + "templates: {rbac: true}", true, "true"},
		{"chart file and switch false and rbac null", off, false, "false"},
		{"chart file and no switch and rbac null", absent, false, "false"},
		{"chart file and switch false and rbac false", off + "templates: {rbac: false}", false, "false"},
		{"chart file and no switch and rbac false", absent + "templates: {rbac: false}", false, "false"},
		{"chart file and switch false and rbac true", off + "templates: {rbac: true}", true, "false"},
		{"existing file and rbac true", existing + "templates: {rbac: true}", true, "true"},
		{"existing file and rbac null", existing, false, "false"},
		{"existing file and rbac false", existing + "templates: {rbac: false}", false, "false"},
		// The chart does not read the value policies with an existing
		// file.
		{"existing file and rbac null and switch true in policies", existing + on, false, "false"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			docs := mustRender(t, args(file(minimal), values(t, c.values))...)
			checkSchema(t, docs)
			checkRole(t, docs, c.rule)
			dep, _ := container(t, docs)
			if got := dep.Spec.Template.Annotations[annotationUserTemplates]; got != c.annotation {
				t.Errorf("the pod annotation %s is %q, want %q", annotationUserTemplates, got, c.annotation)
			}
		})
	}
	// The switch true with rbac false fails, also with
	// --skip-schema-validation.
	failing := args(file(minimal), values(t, on+"templates: {rbac: false}"))
	if got := mustFail(t, failing...); !strings.Contains(got, msgRBAC) {
		t.Errorf("switch true, rbac false: error %q, want the message %q", got, msgRBAC)
	}
	if got := mustFail(t, append(failing, "--skip-schema-validation")...); !strings.Contains(got, msgRBAC) {
		t.Errorf("switch true, rbac false, --skip-schema-validation: error %q, want the message %q", got, msgRBAC)
	}
	if got := mustFail(t, args(file(minimal), values(t, "templates: {rbac: yes-please}"))...); !strings.Contains(got, msgSchema) {
		t.Errorf("templates.rbac with a text: error %q, want an error of the schema", got)
	}

	// The pod annotations of the values stay. The annotation of the chart
	// has priority.
	docs := mustRender(t, args(file(minimal), values(t, on+"podAnnotations: {example.test/a: b, "+annotationUserTemplates+": \"false\"}"))...)
	dep, _ := container(t, docs)
	if a := dep.Spec.Template.Annotations; a["example.test/a"] != "b" || a[annotationUserTemplates] != "true" {
		t.Errorf("pod annotations %v, want example.test/a and the annotation of the chart", a)
	}

	template := func(text string) any {
		t.Helper()
		dep, _ := container(t, mustRender(t, args(file(minimal), values(t, text))...))
		return dep.Spec.Template
	}
	if reflect.DeepEqual(template(on), template(off)) {
		t.Error("a change of the switch does not change the pod template")
	}
	other := "policies: {templates: {enabled: true, maxTemplates: 5}, policies: [{id: b, name: B, scope: chat}]}\n"
	if !reflect.DeepEqual(template(on), template(other)) {
		t.Error("a change of a different key of policies changes the pod template")
	}
}

// RT13: the policy file in the ConfigMap has the content of the value
// policies. A text stays a text, and a number has no exponent.
func TestRT13PolicyFile(t *testing.T) {
	t.Parallel()
	text := `policies:
  defaults:
    env:
      CODE: "007"
  policies:
    - id: personal
      name: Personal sandbox
      scope: user
      runAsUser: 1000000
    - id: by-chat
      name: Chat sandbox
      scope: chat
`
	docs := mustRender(t, args(file(minimal), values(t, text))...)
	content := object[corev1.ConfigMap](t, docs, "ConfigMap", "warren-policies").Data["policies.yaml"]

	var got, want map[string]any
	if err := yaml.Unmarshal([]byte(content), &got); err != nil {
		t.Fatalf("policies.yaml: %v\n%s", err, content)
	}
	var v map[string]map[string]any
	if err := yaml.Unmarshal([]byte(text), &v); err != nil {
		t.Fatal(err)
	}
	want = v["policies"]
	if !reflect.DeepEqual(got, want) {
		t.Errorf("policies.yaml has %v, want %v", got, want)
	}
	if code := got["defaults"].(map[string]any)["env"].(map[string]any)["CODE"]; code != "007" {
		t.Errorf("CODE = %#v, want the text 007", code)
	}
	if !strings.Contains(content, "runAsUser: 1000000\n") || strings.Contains(content, "e+") {
		t.Errorf("policies.yaml does not have the number 1000000 with no exponent:\n%s", content)
	}
	set, err := policy.Parse([]byte(content))
	if err != nil {
		t.Fatalf("policy.Parse: %v\n%s", err, content)
	}
	if n := len(set.List()); n != 2 {
		t.Errorf("policy.Parse found %d policies, want 2", n)
	}

	// Helm reads the names N and Y with no quotation marks as false and
	// true. The chart refuses them at each place of an env map.
	const names, quoted = `{N: "8", Y: "2"}`, `{"N": "8", "Y": "2"}`
	for place, format := range map[string]string{
		"policies.defaults":       "policies: {defaults: {env: %s}, policies: [{id: a, name: A, scope: user}]}",
		"the policy a":            "policies: {policies: [{id: a, name: A, scope: user, env: %s}]}",
		"policies.templates.base": "policies: {templates: {enabled: true, base: {env: %s}}, policies: [{id: a, name: A, scope: user}]}",
	} {
		_, errText, ok := render(t, chartDir, args(file(minimal), values(t, fmt.Sprintf(format, names)))...)
		if want := "The env map of " + place + " has a variable with the name"; ok || !strings.Contains(errText, want) || !strings.Contains(errText, "quotation marks") {
			t.Errorf("%s with N and Y: rendered = %v, error text %q, want the text %q", place, ok, errText, want)
		}
		docs := mustRender(t, args(file(minimal), values(t, fmt.Sprintf(format, quoted)))...)
		content := object[corev1.ConfigMap](t, docs, "ConfigMap", "warren-policies").Data["policies.yaml"]
		if !strings.Contains(content, `N: "8"`) && !strings.Contains(content, `"N": "8"`) {
			t.Errorf("%s with the names in quotation marks has no variable N:\n%s", place, content)
		}
		if _, err := policy.Parse([]byte(content)); err != nil {
			t.Errorf("%s with the names in quotation marks: policy.Parse: %v", place, err)
		}
	}
	// The same applies to the other maps whose names the administrator
	// selects. A change of the name of a network profile can also replace a
	// different profile.
	for _, tc := range []struct{ want, format, name, quoted string }{
		{"The networkProfiles map of policies.templates has a profile with the name", "policies: {templates: {enabled: true, networkProfiles: {internet: {egress: internet}, %s: {egress: none}}}, policies: [{id: a, name: A, scope: user}]}", `off`, `"off"`},
		{"The nodeSelector map of policies.defaults has a label with the name", "policies: {defaults: {nodeSelector: {%s: \"1\"}}, policies: [{id: a, name: A, scope: user}]}", `on`, `"on"`},
		{"The nodeSelector map of the policy a has a label with the name", "policies: {policies: [{id: a, name: A, scope: user, nodeSelector: {%s: \"1\"}}]}", `on`, `"on"`},
		{"The podLabels map of the policy a has a label with the name", "policies: {policies: [{id: a, name: A, scope: user, network: {egress: none, allow: [{namespace: b, podLabels: {%s: \"1\"}}]}}]}", `y`, `"y"`},
		{"The podLabels map of the network profile c has a label with the name", "policies: {templates: {enabled: true, networkProfiles: {internet: {egress: internet}, c: {egress: none, allow: [{namespace: b, podLabels: {%s: \"1\"}}]}}}, policies: [{id: a, name: A, scope: user}]}", `y`, `"y"`},
	} {
		_, errText, ok := render(t, chartDir, args(file(minimal), values(t, fmt.Sprintf(tc.format, tc.name)))...)
		if ok || !strings.Contains(errText, tc.want) || !strings.Contains(errText, "quotation marks") {
			t.Errorf("the name %s: rendered = %v, error text %q, want the text %q", tc.name, ok, errText, tc.want)
		}
		docs := mustRender(t, args(file(minimal), values(t, fmt.Sprintf(tc.format, tc.quoted)))...)
		content := object[corev1.ConfigMap](t, docs, "ConfigMap", "warren-policies").Data["policies.yaml"]
		if !strings.Contains(content, tc.quoted+":") {
			t.Errorf("the name %s in quotation marks is not in the policy file:\n%s", tc.quoted, content)
		}
		if _, err := policy.Parse([]byte(content)); err != nil {
			t.Errorf("the name %s in quotation marks: policy.Parse: %v", tc.quoted, err)
		}
	}
	// The chart does not use the value policies with a ConfigMap of the
	// administrator.
	mustRender(t, args(file(minimal), values(t, "policies: {defaults: {env: "+names+"}}\nexistingPolicyConfigMap: own"))...)
}

// RT14: an item of extraArgs has priority, and the chart keeps its variable.
func TestRT14ExtraArgs(t *testing.T) {
	t.Parallel()
	docs := mustRender(t, args(file(minimal), values(t, "extraArgs: [--log-level=debug]\nlogLevel: info"))...)
	_, c := container(t, docs)
	if !reflect.DeepEqual(c.Args, []string{"--log-level=debug"}) {
		t.Errorf("args %v, want [--log-level=debug]", c.Args)
	}
	if v := env(t, docs)["WARREN_LOG_LEVEL"]; v.Value != "info" {
		t.Errorf("WARREN_LOG_LEVEL = %+v, want info", v)
	}
}

// RT15: each name and each namespace is a text in the output, also when it
// looks like a number, a boolean, or null in YAML. Kubernetes refuses a number
// where it needs a text, and decode does the same. A namespace "null"
// that YAML reads as null puts the Role of the sandbox namespace into the
// release namespace.
func TestRT15NamesAreText(t *testing.T) {
	t.Parallel()
	const name, namespace = "1234", "5678"
	docs, errText, ok := renderRelease(t, name, namespace, chartDir, args(file(minimal),
		[]string{"--set-string", "sandboxNamespace.name=null,connectionKey.existingSecret.name=0x10,tls.existingSecret=123,existingPolicyConfigMap=true,priorityClassName=1e3"},
		[]string{"--set-string", "sandboxImage=0x20,network.dnsNamespace=1e4,network.acceptedNetworkPolicies={456}"},
		[]string{"--set", "network.dnsPorts={5353}"},
		[]string{"--set", "metrics.service.enabled=true,metrics.serviceMonitor.enabled=true"})...)
	if !ok {
		t.Fatalf("helm template failed: %s", errText)
	}
	want := map[key]bool{
		{"ServiceAccount", namespace, name}:              true,
		{"Role", "null", name}:                           true,
		{"RoleBinding", "null", name}:                    true,
		{"Role", namespace, name + "-self"}:              true,
		{"RoleBinding", namespace, name + "-self"}:       true,
		{"Namespace", "", "null"}:                        true,
		{"Deployment", namespace, name}:                  true,
		{"Service", namespace, name}:                     true,
		{"Service", namespace, name + "-metrics"}:        true,
		{"ServiceMonitor", namespace, name + "-metrics"}: true,
		{"NetworkPolicy", namespace, name}:               true,
	}
	if got := keys(docs); !maps.Equal(got, want) || len(docs) != len(want) {
		t.Errorf("objects %v, want %v", got, want)
	}
	for _, d := range docs {
		if k := kinds[d.Kind]; k.new != nil {
			if err := decode(d.raw, k.new()); err != nil {
				t.Errorf("%s %s: %v", d.Kind, d.Metadata.Name, err)
			}
		}
		if got := d.Metadata.Labels["app.kubernetes.io/instance"]; got != name {
			t.Errorf("%s %s: the label app.kubernetes.io/instance is %q, want %q", d.Kind, d.Metadata.Name, got, name)
		}
	}
	for _, n := range []string{name, name + "-self"} {
		rb := object[rbacv1.RoleBinding](t, docs, "RoleBinding", n)
		wantSubjects := []rbacv1.Subject{{Kind: "ServiceAccount", Name: name, Namespace: namespace}}
		if rb.RoleRef.Name != n || !reflect.DeepEqual(rb.Subjects, wantSubjects) {
			t.Errorf("RoleBinding %s: %+v %+v", n, rb.RoleRef, rb.Subjects)
		}
	}
	self := object[rbacv1.Role](t, docs, "Role", name+"-self")
	if got := self.Rules[len(self.Rules)-1].ResourceNames; !slices.Equal(got, []string{namespace}) {
		t.Errorf("Role %s-self: the names of the namespaces are %q, want %q", name, got, namespace)
	}
	dep := object[appsv1.Deployment](t, docs, "Deployment", name)
	pod := dep.Spec.Template.Spec
	if len(pod.Containers) != 1 {
		t.Fatalf("the pod has %d containers, want 1", len(pod.Containers))
	}
	if pod.ServiceAccountName != name || pod.PriorityClassName != "1e3" {
		t.Errorf("serviceAccountName %q, priorityClassName %q, want %q and 1e3", pod.ServiceAccountName, pod.PriorityClassName, name)
	}
	volumes := map[string]string{}
	for _, v := range pod.Volumes {
		switch {
		case v.Secret != nil:
			volumes[v.Name] = v.Secret.SecretName
		case v.ConfigMap != nil:
			volumes[v.Name] = v.ConfigMap.Name
		}
	}
	if wantVolumes := map[string]string{"key": "0x10", "policies": "true", "tls": "123"}; !maps.Equal(volumes, wantVolumes) {
		t.Errorf("volumes %v, want %v", volumes, wantVolumes)
	}
	values := map[string]string{}
	for _, e := range pod.Containers[0].Env {
		values[e.Name] = e.Value
	}
	for variable, want := range map[string]string{
		"WARREN_SANDBOX_NAMESPACE":         "null",
		"WARREN_SANDBOX_IMAGE":             "0x20",
		"WARREN_DNS_NAMESPACE":             "1e4",
		"WARREN_DNS_PORTS":                 "5353",
		"WARREN_ACCEPTED_NETWORK_POLICIES": "456",
	} {
		if values[variable] != want {
			t.Errorf("%s = %q, want %q", variable, values[variable], want)
		}
	}

	// The chart makes the ConfigMap of the policy file.
	docs, errText, ok = renderRelease(t, name, namespace, chartDir, file(minimal)...)
	if !ok {
		t.Fatalf("helm template failed: %s", errText)
	}
	if cm := object[corev1.ConfigMap](t, docs, "ConfigMap", name+"-policies"); cm.Namespace != namespace {
		t.Errorf("the ConfigMap is in the namespace %q, want %q", cm.Namespace, namespace)
	}
}

package kube

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/yaml"

	"github.com/coderpunch/warren/internal/metrics"
)

// The tests of the test of the network plugin in a namespace with a network
// policy of a different owner (docs/isolation.md, section 4).

const (
	// allowAll permits each connection to each pod of the namespace.
	allowAll = `{podSelector: {}, policyTypes: [Ingress], ingress: [{}]}`
	// allowNamespace permits the pods of the sandbox namespace.
	allowNamespace = `{podSelector: {}, policyTypes: [Ingress], ingress: [{from: [{podSelector: {}}]}]}`
	// allowRouter permits the pods of a namespace that has a label. Warren
	// does not know that its own namespace does not have it.
	allowRouter = `{podSelector: {}, policyTypes: [Ingress], ingress: [{from: [{namespaceSelector: {matchLabels: {team: network}}}]}]}`

	notApplied = "THE CLUSTER DOES NOT APPLY NETWORK POLICIES"
	noTest     = "warren cannot test if the cluster applies network policies"
	applied    = "the cluster applies network policies"
)

// policySpec reads the rules of a network policy.
func policySpec(t *testing.T, text string) networkingv1.NetworkPolicySpec {
	t.Helper()
	var spec networkingv1.NetworkPolicySpec
	if err := yaml.UnmarshalStrict([]byte(text), &spec); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	return spec
}

// writePolicy makes a network policy of a different owner, or changes its
// rules.
func (e *testEnv) writePolicy(name, text string) {
	e.t.Helper()
	ctx := context.Background()
	policies := e.client.NetworkingV1().NetworkPolicies(testNamespace)
	np, err := policies.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		np = &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace}, Spec: policySpec(e.t, text)}
		_, err = policies.Create(ctx, np, metav1.CreateOptions{})
	} else if err == nil {
		np.Spec = policySpec(e.t, text)
		_, err = policies.Update(ctx, np, metav1.UpdateOptions{})
	}
	if err != nil {
		e.t.Fatal(err)
	}
}

// deletePolicy deletes a network policy of a different owner.
func (e *testEnv) deletePolicy(name string) {
	e.t.Helper()
	if err := e.client.NetworkingV1().NetworkPolicies(testNamespace).Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil {
		e.t.Fatal(err)
	}
}

// stoppablePlugin is enforcingCluster with one runtime class, the clock of the
// test, and a log. When the value is true, the network plugin of the cluster
// applies no policy.
func stoppablePlugin(t *testing.T, afterDial func(e *testEnv, ownPolicy bool)) (*testEnv, *atomic.Bool, *syncBuffer) {
	t.Helper()
	e := enforcingCluster(t, afterDial)
	stopped, logs := &atomic.Bool{}, &syncBuffer{}
	dial := e.m.cfg.Dial
	e.m.cfg.Dial = func(ctx context.Context, address string) error {
		if err := dial(ctx, address); !stopped.Load() {
			return err
		}
		return nil
	}
	e.m.cfg.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	e.m.canaryNow = e.clock.Now
	e.usePolicies(oneClass)
	e.m.setEnforcement(enforcementUnknown)
	return e, stopped, logs
}

// A platform puts a policy into each namespace that permits each connection.
// The network plugin is correct, and the connections of step 2 are
// successful. The test has no result, and the log and the readiness page name
// the policy. The proof of a previous test stays. With no such proof, warren
// is not ready. After a correction of the policy, the next test has the proof.
func TestNetworkTestWithAPolicyThatPermitsWarren(t *testing.T) {
	ctx := context.Background()
	const name = "platform-allow"
	corrections := map[string]func(e *testEnv){
		"the policy is gone": func(e *testEnv) { e.deletePolicy(name) },
		"the policy does not select the test pod": func(e *testEnv) {
			e.writePolicy(name, `{podSelector: {matchExpressions: [{key: warren.coderpunch.io/canary, operator: DoesNotExist}]}, policyTypes: [Ingress], ingress: [{}]}`)
		},
		"the policy permits a different namespace": func(e *testEnv) {
			e.writePolicy(name, `{podSelector: {}, policyTypes: [Ingress], ingress: [{from: [{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: monitoring}}}]}]}`)
		},
	}
	const problem = "the sandbox namespace " + testNamespace + " has network policies that can permit warren to connect to the test pod (platform-allow), thus the test has no result. " +
		"Each of them must not select the test pod, or must not permit warren. " +
		"To exclude the test pod, add the item {key: warren.coderpunch.io/canary, operator: DoesNotExist} to the matchExpressions of the podSelector. " +
		"If these policies do not permit warren, the cluster does not apply network policies"
	for correction, correct := range corrections {
		for _, accepted := range []bool{true, false} {
			for _, proof := range []bool{true, false} {
				t.Run(correction, func(t *testing.T) {
					e, _, logs := stoppablePlugin(t, nil)
					if accepted {
						e.m.cfg.Network.AcceptedPolicies = []string{name}
					}
					alice := userRef("alice")
					result, line := enforcementUnknown, "the test of the network policies is not complete: "+problem
					records := 1
					if proof {
						e.m.examineEnforcement(ctx, "")
						e.acquire(alice).Release()
						result, line = enforcementProven, "the last test of the network policies had no result: "+problem
						records = 2
					}
					e.writePolicy(name, allowAll)
					e.m.Reap(ctx)
					e.m.examineEnforcement(ctx, "")

					if got := e.m.enforcementOf(""); got != result {
						t.Errorf("result = %d, want %d: the network plugin is correct", got, result)
					}
					ready, lines := e.m.Readiness()
					if proof {
						lines = lines[1:]
						// A sandbox that operates continues.
						e.acquire(alice).Release()
					}
					if ready != proof || !slices.Equal(lines, []string{line}) {
						t.Errorf("Readiness = %v %q, want %v %q", ready, lines, proof, line)
					}
					if r := logRecords(t, logs, noTest); len(r) != 1 || r[0]["error"] != problem || r[0]["level"] != "WARN" {
						t.Errorf("warnings = %v, want one with the name of the policy", r)
					}

					correct(e)
					e.m.examineEnforcement(ctx, "")
					if ready, lines := e.m.Readiness(); !ready || !slices.Equal(lines, []string{"ok"}) {
						t.Errorf("Readiness after the correction = %v %q, want true [ok]", ready, lines)
					}
					// The record of the proof also ends the time with no
					// result.
					if r := logRecords(t, logs, applied); len(r) != records {
						t.Errorf("records %q = %d, want %d", applied, len(r), records)
					}
					if strings.Contains(logs.String(), notApplied) {
						t.Error("warren told the administrator to install a network plugin")
					}
				})
			}
		}
	}
}

// On a cluster that ignores network policies, a policy that cannot permit
// warren does not change the result. The policy of the test pod permits
// warren until step 2, and it also does not change the result.
func TestNotEnforcedWithAPolicyThatDoesNotPermitWarren(t *testing.T) {
	for name, text := range map[string]string{
		"no policy":                      "",
		"pods of the namespace":          allowNamespace,
		"a different namespace":          `{podSelector: {}, policyTypes: [Ingress], ingress: [{from: [{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: monitoring}}}]}]}`,
		"a different port":               `{podSelector: {}, policyTypes: [Ingress], ingress: [{ports: [{protocol: TCP, port: 9090}]}]}`,
		"a different pod":                `{podSelector: {matchLabels: {app: database}}, policyTypes: [Ingress], ingress: [{}]}`,
		"the exception for the test pod": `{podSelector: {matchExpressions: [{key: warren.coderpunch.io/canary, operator: DoesNotExist}]}, policyTypes: [Ingress], ingress: [{}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			e, stopped, logs := stoppablePlugin(t, nil)
			stopped.Store(true)
			if text != "" {
				e.writePolicy("platform", text)
			}
			e.m.examineEnforcement(context.Background(), "")
			if got, problem := e.m.enforcementOf(""), e.m.classProblem(""); got != enforcementAbsent || problem != "" {
				t.Errorf("result = %d, problem %q, want %d", got, problem, enforcementAbsent)
			}
			// The record first names the causes that warren cannot see.
			causes := strings.Index(logs.String(), "a policy that is not a NetworkPolicy object of the API group networking.k8s.io in the sandbox namespace")
			install := strings.Index(logs.String(), "install a network plugin")
			if !strings.Contains(logs.String(), notApplied) || causes < 0 || install < causes {
				t.Errorf("log = %s", logs)
			}
		})
	}
}

// permittedBy decides for each part of a rule. A part that warren cannot
// compare counts as a part that permits warren.
func TestPolicyThatCanPermitWarren(t *testing.T) {
	pod := map[string]string{LabelCanary: "true", LabelStart: "warren-canary-00000001", "added-by-a-webhook": "yes"}
	inCluster := NetworkConfig{WarrenNamespace: "warren-system", WarrenPodLabels: map[string]string{"app.kubernetes.io/name": "warren"}}
	outside := NetworkConfig{IngressCIDRs: []string{"192.0.2.0/24"}}
	type row struct {
		text string
		want bool
	}
	check := func(t *testing.T, network NetworkConfig, source string, form string, rows []row) {
		t.Helper()
		c := canaryConnection{network: network, port: terminalPort}
		if source != "" {
			c.source = netip.MustParseAddr(source)
		}
		for _, r := range rows {
			np := &networkingv1.NetworkPolicy{Spec: policySpec(t, strings.Replace(form, "%", r.text, 1))}
			if got := c.permittedBy(np, pod); got != r.want {
				t.Errorf("%s: %v, want %v", r.text, got, r.want)
			}
		}
	}

	t.Run("pods and types", func(t *testing.T) {
		check(t, inCluster, "10.1.2.3", "%", []row{
			{`{podSelector: {}, ingress: [{}]}`, true},
			{`{podSelector: {}, policyTypes: [Ingress], ingress: [{}]}`, true},
			{`{podSelector: {}, policyTypes: [Egress], ingress: [{}]}`, true},
			{`{podSelector: {}, policyTypes: [Ingress]}`, false},
			{`{podSelector: {}, policyTypes: [Egress], egress: [{}]}`, false},
			{`{podSelector: {}, ingress: [{from: [{podSelector: {}}]}, {}]}`, true},
			{`{podSelector: {matchLabels: {warren.coderpunch.io/canary: "true"}}, ingress: [{}]}`, true},
			{`{podSelector: {matchLabels: {added-by-a-webhook: "yes"}}, ingress: [{}]}`, true},
			{`{podSelector: {matchLabels: {app: database}}, ingress: [{}]}`, false},
			{`{podSelector: {matchExpressions: [{key: warren.coderpunch.io/canary, operator: DoesNotExist}]}, ingress: [{}]}`, false},
			{`{podSelector: {matchExpressions: [{key: app, operator: Near}]}, ingress: [{}]}`, true},
		})
	})
	t.Run("ports", func(t *testing.T) {
		check(t, inCluster, "10.1.2.3", "{podSelector: {}, ingress: [{ports: [%]}]}", []row{
			{``, true},
			{`{port: 8000}`, true},
			{`{protocol: TCP, port: 8000}`, true},
			{`{protocol: TCP}`, true},
			{`{port: 9090}, {port: 8000}`, true},
			{`{port: 7990, endPort: 8000}`, true},
			{`{port: 8000, endPort: 8010}`, true},
			{`{port: 8001, endPort: 8010}`, false},
			{`{port: 9090}`, false},
			{`{protocol: UDP}`, false},
			{`{protocol: UDP, port: 8000}`, false},
			{`{protocol: SCTP, port: 8000}`, false},
			{`{port: http}`, true},
			{`{protocol: TCP, port: metrics}`, true},
			{`{protocol: UDP, port: dns}`, false},
			// The ports of a service mesh.
			{`{port: 15008}`, true},
			{`{port: 4143}`, true},
			{`{port: 15000, endPort: 15010}`, true},
			{`{protocol: UDP, port: 15008}`, false},
		})
		// One rule must have the port and the source.
		check(t, inCluster, "10.1.2.3", "{podSelector: {}, ingress: [%]}", []row{
			{`{ports: [{port: 8000}], from: [{namespaceSelector: {}}]}`, true},
			{`{ports: [{port: 8000}], from: [{podSelector: {}}]}`, false},
			{`{ports: [{port: 9090}], from: [{namespaceSelector: {}}]}, {ports: [{port: 8000}], from: [{podSelector: {}}]}`, false},
		})
	})
	const peers = "{podSelector: {}, ingress: [{from: [%]}]}"
	t.Run("selectors", func(t *testing.T) {
		check(t, inCluster, "10.1.2.3", peers, []row{
			{``, true},
			{`{podSelector: {}}`, false},
			{`{podSelector: {matchLabels: {app.kubernetes.io/name: warren}}}`, false},
			{`{namespaceSelector: {}}`, true},
			{`{podSelector: {}}, {namespaceSelector: {}}`, true},
			{`{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: warren-system}}}`, true},
			{`{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: monitoring}}}`, false},
			{`{namespaceSelector: {matchExpressions: [{key: kubernetes.io/metadata.name, operator: In, values: [monitoring, warren-system]}]}}`, true},
			{`{namespaceSelector: {matchExpressions: [{key: kubernetes.io/metadata.name, operator: In, values: [monitoring]}]}}`, false},
			{`{namespaceSelector: {matchExpressions: [{key: kubernetes.io/metadata.name, operator: NotIn, values: [warren-system]}]}}`, false},
			{`{namespaceSelector: {matchExpressions: [{key: kubernetes.io/metadata.name, operator: NotIn, values: [monitoring]}]}}`, true},
			{`{namespaceSelector: {matchExpressions: [{key: kubernetes.io/metadata.name, operator: Exists}]}}`, true},
			{`{namespaceSelector: {matchExpressions: [{key: kubernetes.io/metadata.name, operator: DoesNotExist}]}}`, false},
			// Warren does not know the other labels of its namespace.
			{`{namespaceSelector: {matchLabels: {team: network}}}`, true},
			{`{namespaceSelector: {matchExpressions: [{key: team, operator: DoesNotExist}]}}`, true},
			{`{namespaceSelector: {matchLabels: {team: network, kubernetes.io/metadata.name: monitoring}}}`, false},
			{`{namespaceSelector: {matchExpressions: [{key: team, operator: Near}]}}`, true},
			{`{namespaceSelector: {}, podSelector: {matchLabels: {app.kubernetes.io/name: warren}}}`, true},
			{`{namespaceSelector: {}, podSelector: {matchLabels: {app.kubernetes.io/name: prometheus}}}`, false},
			{`{namespaceSelector: {}, podSelector: {matchExpressions: [{key: app.kubernetes.io/name, operator: DoesNotExist}]}}`, false},
			{`{namespaceSelector: {}, podSelector: {matchLabels: {app: prometheus}}}`, true},
			{`{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: monitoring}}, podSelector: {matchLabels: {app.kubernetes.io/name: warren}}}`, false},
		})
		// Warren is not a pod of the cluster.
		check(t, outside, "10.1.2.3", peers, []row{
			{``, true},
			{`{namespaceSelector: {}}`, false},
			{`{namespaceSelector: {matchLabels: {team: network}}}`, false},
			{`{podSelector: {}}`, false},
		})
	})
	t.Run("networks", func(t *testing.T) {
		check(t, inCluster, "10.1.2.3", peers, []row{
			{`{ipBlock: {cidr: 0.0.0.0/0}}`, true},
			{`{ipBlock: {cidr: 10.1.0.0/16}}`, true},
			{`{ipBlock: {cidr: 10.1.2.3/32}}`, true},
			{`{ipBlock: {cidr: 10.2.0.0/16}}`, false},
			{`{ipBlock: {cidr: "::/0"}}`, false},
			{`{ipBlock: {cidr: 10.0.0.0/8, except: [10.1.0.0/16]}}`, false},
			{`{ipBlock: {cidr: 10.0.0.0/8, except: [10.2.0.0/16, 10.1.2.3/32]}}`, false},
			{`{ipBlock: {cidr: 10.0.0.0/8, except: [10.2.0.0/16]}}`, true},
			{`{ipBlock: {cidr: 10.2.0.0/16}}, {ipBlock: {cidr: 10.1.0.0/16}}`, true},
			// Kubernetes accepts these networks, and netip does not compare them.
			{`{ipBlock: {cidr: 10.2.0.0/016}}`, true},
			{`{ipBlock: {cidr: "::ffff:10.2.0.0/112"}}`, true},
			{`{ipBlock: {cidr: 10.0.0.0/8, except: [10.1.0.0/016]}}`, true},
		})
		check(t, inCluster, "fd00::5", peers, []row{
			{`{ipBlock: {cidr: "fd00::/64"}}`, true},
			{`{ipBlock: {cidr: "::/0", except: ["fd00::/8"]}}`, false},
			{`{ipBlock: {cidr: 0.0.0.0/0}}`, false},
		})
		// Warren cannot find its address.
		check(t, inCluster, "", peers, []row{{`{ipBlock: {cidr: 10.2.0.0/16}}`, true}, {`{podSelector: {}}`, false}})
		// A gateway can change the address to an address of IngressCIDRs.
		check(t, outside, "10.1.2.3", peers, []row{
			{`{ipBlock: {cidr: 10.1.0.0/16}}`, true},
			{`{ipBlock: {cidr: 192.0.0.0/16}}`, true},
			{`{ipBlock: {cidr: 192.0.2.128/25}}`, true},
			{`{ipBlock: {cidr: 198.51.100.0/24}}`, false},
			{`{ipBlock: {cidr: 192.0.0.0/16, except: [192.0.2.0/24]}}`, false},
			{`{ipBlock: {cidr: 192.0.0.0/16, except: [192.0.2.0/25]}}`, true},
		})
	})
}

// Each of the two lists of the test compares a policy with the test pod as it
// is in the cluster: an admission webhook adds a label to the pod. It also
// compares the policy with the address from which warren connects to that pod.
// The policy is in one list only: it goes away or comes during step 2.
func TestPolicyForTheTestPodInTheCluster(t *testing.T) {
	const name = "platform-allow"
	for network, want := range map[string]int32{"10.1.0.0/16": enforcementUnknown, "10.2.0.0/16": enforcementAbsent} {
		text := `{podSelector: {matchLabels: {added-by-a-webhook: "yes"}}, policyTypes: [Ingress], ingress: [{from: [{ipBlock: {cidr: ` + network + `}}]}]}`
		for _, first := range []bool{true, false} {
			var changed bool
			e, stopped, _ := stoppablePlugin(t, func(e *testEnv, ownPolicy bool) {
				switch {
				case ownPolicy || changed:
					return
				case first:
					e.deletePolicy(name)
				default:
					e.writePolicy(name, text)
				}
				changed = true
			})
			stopped.Store(true)
			e.client.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
				a.(k8stesting.CreateAction).GetObject().(*corev1.Pod).Labels["added-by-a-webhook"] = "yes"
				return false, nil, nil
			})
			e.m.canarySource = func(address string) netip.Addr {
				if address != "10.9.0.1:8000" {
					t.Errorf("destination = %q, want the address of the test pod", address)
				}
				return netip.MustParseAddr("10.1.2.3")
			}
			if first {
				e.writePolicy(name, text)
			}
			e.m.examineEnforcement(context.Background(), "")
			if got := e.m.enforcementOf(""); got != want || !changed {
				t.Errorf("network %s, in the first list %v: result = %d, want %d: %q", network, first, got, want, e.m.classProblem(""))
			}
		}
	}
}

// sourceAddress gives the address of the interface that has the route to the
// test pod, in the form that a network can compare.
func TestSourceAddress(t *testing.T) {
	if got := sourceAddress("127.0.0.1:8000"); got != netip.MustParseAddr("127.0.0.1") {
		t.Errorf("source address = %v, want 127.0.0.1", got)
	}
	if got := sourceAddress("not an address"); got.IsValid() {
		t.Errorf("source address with no destination = %v, want no address", got)
	}
}

// A network plugin applies a change some seconds later. A policy that goes
// away, changes, or comes during step 2 possibly permitted the connections.
func TestPolicyThatChangesDuringTheSecondStep(t *testing.T) {
	cases := map[string]struct {
		before string
		change func(e *testEnv)
	}{
		"goes away": {allowAll, func(e *testEnv) { e.deletePolicy("platform-allow") }},
		"changes":   {allowAll, func(e *testEnv) { e.writePolicy("platform-allow", allowNamespace) }},
		"comes":     {"", func(e *testEnv) { e.writePolicy("platform-allow", allowAll) }},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var e *testEnv
			e, attempts := canaryEnv(t, func(n int32) error {
				if n == 2 {
					c.change(e)
				}
				return nil
			})
			if c.before != "" {
				e.writePolicy("platform-allow", c.before)
			}
			e.m.setEnforcement(enforcementProven)
			e.m.examineEnforcement(context.Background(), "")
			if got := e.m.enforcementOf(""); got != enforcementProven || attempts.Load() != canaryAttempts {
				t.Errorf("result = %d after %d attempts, want %d", got, attempts.Load(), enforcementProven)
			}
			if problem := e.m.classProblem(""); !strings.Contains(problem, "(platform-allow), thus the test has no result") {
				t.Errorf("problem = %q, want the name of the policy", problem)
			}
		})
	}
}

// failPolicyLists makes the list requests with these numbers fail. The numbers
// start at 1 for the next request.
func (e *testEnv) failPolicyLists(numbers ...int32) {
	var n atomic.Int32
	e.client.PrependReactor("list", "networkpolicies", func(k8stesting.Action) (bool, runtime.Object, error) {
		if slices.Contains(numbers, n.Add(1)) {
			return true, nil, errors.New("etcd timeout")
		}
		return false, nil, nil
	})
}

// The test lists the network policies before step 2, and again when the
// connections are successful. Without a list, warren does not know if a
// policy permitted the connections. A refused connection needs no list.
func TestNetworkTestThatCannotListThePolicies(t *testing.T) {
	const failed = "list the network policies in the middle of the test: etcd timeout"
	cases := map[string]struct {
		lists   []int32
		stopped bool
		policy  string
		result  int32
		problem string
	}{
		"first list, refused connections":    {[]int32{1}, false, "", enforcementProven, ""},
		"first list, successful connections": {[]int32{1}, true, "", enforcementUnknown, failed},
		"first list, and the second list has a policy": {[]int32{1}, false, allowAll, enforcementUnknown,
			"(platform-allow), thus the test has no result"},
		"second list": {[]int32{2}, true, "", enforcementUnknown, failed},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e, stopped, _ := stoppablePlugin(t, nil)
			stopped.Store(c.stopped)
			if c.policy != "" {
				e.writePolicy("platform-allow", c.policy)
			}
			e.failPolicyLists(c.lists...)
			e.m.examineEnforcement(context.Background(), "")
			got, problem := e.m.enforcementOf(""), e.m.classProblem("")
			if got != c.result || !strings.Contains(problem, c.problem) || c.problem == "" && problem != "" {
				t.Errorf("result = %d, problem %q, want %d and %q", got, problem, c.result, c.problem)
			}
		})
	}
}

// The controller of a network plugin can put a finalizer on each network
// policy. The policy of the test pod then possibly exists for a long time
// after its delete request, and a correct cluster applies it. The text names
// the finalizer. A later test with no such object has a result.
func TestPolicyOfTheTestPodWithAFinalizer(t *testing.T) {
	const finalizer = "networking.example/resources"
	ctx := context.Background()
	e, stopped, logs := stoppablePlugin(t, nil)
	e.m.setEnforcement(enforcementProven)
	var controller atomic.Bool
	controller.Store(true)
	e.client.PrependReactor("create", "networkpolicies", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if controller.Load() {
			np := a.(k8stesting.CreateAction).GetObject().(*networkingv1.NetworkPolicy)
			np.Finalizers = []string{finalizer}
		}
		return false, nil, nil
	})
	// An API server keeps an object with a finalizer.
	e.client.PrependReactor("delete", "networkpolicies", func(a k8stesting.Action) (bool, runtime.Object, error) {
		obj, err := e.client.Tracker().Get(policyResource, testNamespace, a.(k8stesting.DeleteAction).GetName())
		if err != nil || len(obj.(*networkingv1.NetworkPolicy).Finalizers) == 0 {
			return false, nil, nil
		}
		np := obj.(*networkingv1.NetworkPolicy)
		now := metav1.NewTime(e.clock.Now())
		np.DeletionTimestamp = &now
		return true, nil, e.client.Tracker().Update(policyResource, np, testNamespace)
	})
	e.m.examineEnforcement(ctx, "")
	problem := e.m.classProblem("")
	if e.m.enforcementOf("") != enforcementProven || !canaryName.MatchString(problem) || !strings.Contains(problem, "("+finalizer+")") {
		t.Errorf("result = %d, problem %q, want the proof, the policy, and its finalizer", e.m.enforcementOf(""), problem)
	}
	if strings.Contains(logs.String(), notApplied) {
		t.Error("warren told the administrator to install a network plugin")
	}
	// The controller and the network plugin stopped.
	controller.Store(false)
	stopped.Store(true)
	e.m.examineEnforcement(ctx, "")
	if got := e.m.enforcementOf(""); got != enforcementAbsent {
		t.Errorf("result with no finalizer = %d, want %d", got, enforcementAbsent)
	}
}

// Many platforms put a policy into each namespace for their router. Warren
// cannot exclude it, but the test with the proof shows that it does not permit
// warren. The policy then does not hide a network plugin that stopped. A
// policy with different rules, a new policy, and a policy that was in no test
// with the proof count.
func TestStoppedPluginWithAHarmlessPolicy(t *testing.T) {
	const namedPort = `{podSelector: {}, policyTypes: [Ingress], ingress: [{ports: [{port: http}], from: [{namespaceSelector: {matchLabels: {team: network}}}]}]}`
	cases := map[string]struct {
		text string
		// change runs after the test with the proof. The plugin stops then.
		change func(e *testEnv)
		// names is empty when the result must be "not applied".
		names string
	}{
		"no change": {allowRouter, func(*testEnv) {}, ""},
		"a new label of the policy": {allowRouter, func(e *testEnv) {
			policies := e.client.NetworkingV1().NetworkPolicies(testNamespace)
			np, err := policies.Get(context.Background(), "router", metav1.GetOptions{})
			if err == nil {
				np.Labels = map[string]string{"a": "b"}
				_, err = policies.Update(context.Background(), np, metav1.UpdateOptions{})
			}
			if err != nil {
				e.t.Fatal(err)
			}
		}, ""},
		"different rules": {allowRouter, func(e *testEnv) { e.writePolicy("router", allowAll) }, "router"},
		"a new policy":    {allowRouter, func(e *testEnv) { e.writePolicy("platform-allow", allowAll) }, "platform-allow"},
		"the same name": {allowRouter, func(e *testEnv) {
			e.deletePolicy("router")
			e.writePolicy("router", allowRouter)
		}, "router"},
		// The number of a port name depends on the other pods.
		"a port name": {namedPort, func(*testEnv) {}, "router"},
		"a new record of the class": {allowRouter, func(e *testEnv) {
			e.m.syncClasses(nil, e.clock.Now())
			e.m.setEnforcement(enforcementProven)
		}, "router"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			e, stopped, logs := stoppablePlugin(t, nil)
			e.writePolicy("router", c.text)
			// The record stays until the next test with the proof.
			for range 2 {
				e.m.examineEnforcement(ctx, "")
			}
			if e.m.enforcementOf("") != enforcementProven {
				t.Fatalf("no proof on a cluster that applies network policies: %q", e.m.classProblem(""))
			}
			c.change(e)
			stopped.Store(true)
			e.m.examineEnforcement(ctx, "")
			if c.names != "" {
				if got, problem := e.m.enforcementOf(""), e.m.classProblem(""); got != enforcementProven || !strings.Contains(problem, "("+c.names+")") {
					t.Errorf("result = %d, problem %q, want the proof and the name %s", got, problem, c.names)
				}
				return
			}
			if got := e.m.enforcementOf(""); got != enforcementAbsent {
				t.Errorf("result = %d, want %d: %q", got, enforcementAbsent, e.m.classProblem(""))
			}
			// The record has the name: a new label of the namespace of warren
			// can make the policy a policy that permits warren.
			if text := logs.String(); !strings.Contains(text, notApplied) || !strings.Contains(text, "to connect to the test pod (router)") {
				t.Errorf("log = %s", text)
			}
		})
	}
}

// A person makes a policy narrower during step 2, and the platform writes its
// own rules again before the end of the test. The cluster refused warren with
// the narrower rules only, thus the test is no proof for the rules of the
// platform.
func TestPolicyThatIsNarrowerDuringTheSecondStep(t *testing.T) {
	var before, after atomic.Bool
	e, _, _ := stoppablePlugin(t, func(e *testEnv, ownPolicy bool) {
		switch {
		case !ownPolicy && before.CompareAndSwap(true, false):
			e.writePolicy("platform-allow", allowNamespace)
		case ownPolicy && !before.Load() && after.CompareAndSwap(true, false):
			e.writePolicy("platform-allow", allowAll)
		}
	})
	e.writePolicy("platform-allow", allowAll)
	before.Store(true)
	after.Store(true)
	e.m.examineEnforcement(context.Background(), "")
	if e.m.enforcementOf("") != enforcementProven || after.Load() {
		t.Fatalf("result = %d, problem %q", e.m.enforcementOf(""), e.m.classProblem(""))
	}
	e.m.examineEnforcement(context.Background(), "")
	if got, problem := e.m.enforcementOf(""), e.m.classProblem(""); got != enforcementProven || !strings.Contains(problem, "(platform-allow)") {
		t.Errorf("result = %d, problem %q, want the proof and the name of the policy", got, problem)
	}
}

// A list request that fails in a test with the proof keeps the record of the
// policies that do not permit warren.
func TestHarmlessPolicyAfterAFailedList(t *testing.T) {
	e, stopped, _ := stoppablePlugin(t, nil)
	e.writePolicy("router", allowRouter)
	e.m.examineEnforcement(context.Background(), "")
	e.failPolicyLists(1)
	e.m.examineEnforcement(context.Background(), "")
	if e.m.enforcementOf("") != enforcementProven {
		t.Fatalf("no proof: %q", e.m.classProblem(""))
	}
	stopped.Store(true)
	e.m.examineEnforcement(context.Background(), "")
	if got := e.m.enforcementOf(""); got != enforcementAbsent {
		t.Errorf("result = %d, want %d: %q", got, enforcementAbsent, e.m.classProblem(""))
	}
}

// The warning comes one time in one hour for the same names. The names are in
// sorted order, and the text has a maximum of 5 names.
func TestWarningForAPolicyThatPermitsWarren(t *testing.T) {
	ctx := context.Background()
	e, _, logs := stoppablePlugin(t, nil)
	e.writePolicy("platform-b", allowAll)
	e.writePolicy("platform-a", allowAll)
	examine := func(records int, names string) {
		t.Helper()
		e.m.examineEnforcement(ctx, "")
		e.clock.Advance(20 * time.Minute)
		r := logRecords(t, logs, noTest)
		if len(r) != records || !strings.Contains(r[len(r)-1]["error"].(string), "("+names+")") {
			t.Errorf("warnings = %v, want %d, and the last one with %s", r, records, names)
		}
	}
	for range 3 {
		examine(1, "platform-a, platform-b")
	}
	examine(2, "platform-a, platform-b")
	e.deletePolicy("platform-a")
	examine(3, "platform-b")
	for _, name := range []string{"f", "e", "d", "c", "a"} {
		e.writePolicy("platform-"+name, allowAll)
	}
	examine(4, "platform-a, platform-b, platform-c, platform-d, platform-e, ...")
}

// After a test in which a policy possibly permitted warren, a class with the
// proof gets its next test in 15 minutes. The wait is not one hour, because
// the network plugin possibly stopped. A shorter interval stays. A class with
// no proof keeps its wait of one minute. The time of a different class does
// not change.
func TestNextTestAfterAPolicyThatPermitsWarren(t *testing.T) {
	cases := []struct {
		result         int32
		interval, want time.Duration
	}{
		{enforcementProven, time.Hour, 15 * time.Minute},
		{enforcementProven, 10 * time.Minute, 10 * time.Minute},
		{enforcementUnknown, time.Hour, time.Minute},
		{enforcementAbsent, time.Hour, time.Minute},
	}
	for _, c := range cases {
		e, _, _ := stoppablePlugin(t, nil)
		e.m.cfg.CanaryInterval = c.interval
		e.writePolicy("platform-allow", allowAll)
		e.usePolicies(threeClasses)
		e.m.setEnforcement(c.result)
		other, _ := e.m.classRecord("gvisor")
		e.clock.Advance(time.Minute)
		e.m.examineEnforcement(context.Background(), "")
		if r, _ := e.m.classRecord("gvisor"); r.result != c.result || !r.due.Equal(other.due) {
			t.Errorf("result %d: the class gvisor has the result %d and the next test at %v, want no change", c.result, r.result, r.due)
		}
		r, _ := e.m.classRecord("")
		if got := r.due.Sub(e.clock.Now()); got != c.want || r.result != c.result || r.problem == "" {
			t.Errorf("result %d with the interval %v: next test after %v, want %v (result %d, problem %q)", c.result, c.interval, got, c.want, r.result, r.problem)
		}
	}
}

// The readiness page has a line for a class with the proof whose last test
// had no result, for each cause. The status stays "ready". A class with the
// result "not applied" keeps its text and gets the cause. A test with a result
// removes the cause.
func TestReadinessAfterATestWithNoResult(t *testing.T) {
	const class = "kata-sandbox"
	ctx := context.Background()
	var ignores, refused atomic.Bool
	e := classEnv(t, oneClass+"  - {id: kata, name: Kata, scope: user, runtimeClassName: kata-sandbox}\n", func(int32) error {
		if ignores.Load() {
			return nil
		}
		return errTimeout
	})
	e.refuseCanary(&refused, "exceeded\nquota")
	want := func(ready bool, lines ...string) {
		t.Helper()
		if gotReady, got := e.m.Readiness(); gotReady != ready || !slices.Equal(got, lines) {
			t.Errorf("Readiness = %v %q, want %v %q", gotReady, got, ready, lines)
		}
	}
	const cause = "make the test pod: exceeded quota"
	e.m.examineEnforcement(ctx, "")
	e.m.examineEnforcement(ctx, class)
	want(true, "ok")

	refused.Store(true)
	e.m.examineEnforcement(ctx, class)
	want(true, "ok", "the last test of the network policies had no result: "+cause+" (runtime class kata-sandbox)")
	e.m.examineEnforcement(ctx, "")
	want(true, "ok", "the last test of the network policies had no result: "+cause,
		"the last test of the network policies had no result: "+cause+" (runtime class kata-sandbox)")
	if reason := e.m.NotReadyReason(); reason != "" {
		t.Errorf("NotReadyReason = %q, want no text", reason)
	}

	refused.Store(false)
	ignores.Store(true)
	e.m.examineEnforcement(ctx, class)
	want(true, "ok", "the last test of the network policies had no result: "+cause, "the cluster does not apply network policies (runtime class kata-sandbox)")
	refused.Store(true)
	e.m.examineEnforcement(ctx, class)
	want(true, "ok", "the last test of the network policies had no result: "+cause,
		"the cluster does not apply network policies. The last test had no result: "+cause+" (runtime class kata-sandbox)")

	refused.Store(false)
	ignores.Store(false)
	e.m.examineEnforcement(ctx, "")
	e.m.examineEnforcement(ctx, class)
	want(true, "ok")

	// With the skip flag, no test operates, and the page has no such line.
	refused.Store(true)
	e.m.examineEnforcement(ctx, class)
	e.m.cfg.Network.SkipEnforcementCheck = true
	want(true, "ok")
}

// The gauge has the time of the last test with a result: the proof, or "not
// applied". A test with no result does not change it, and a class with no
// such test has no series.
func TestNetworkTestLastResultGauge(t *testing.T) {
	const gauge = `warren_network_test_last_result_timestamp_seconds{runtime_class=""} `
	ctx := context.Background()
	e, stopped, _ := stoppablePlugin(t, nil)
	var refused atomic.Bool
	e.refuseCanary(&refused, "exceeded quota")
	reg := metrics.New("1")
	cfg := e.m.cfg
	cfg.Metrics = reg
	m := e.newManager(cfg)
	m.canaryNow = e.clock.Now
	examine := func(want string) {
		t.Helper()
		if want != "" {
			m.examineEnforcement(ctx, "")
		}
		_, got, _ := strings.Cut(metricsText(reg), gauge)
		if got, _, _ = strings.Cut(got, "\n"); got != want {
			t.Errorf("time of the last result = %q, want %q", got, want)
		}
	}
	examine("")
	examine("1.7672256e+09")
	e.clock.Advance(time.Hour)
	refused.Store(true)
	examine("1.7672256e+09")
	refused.Store(false)
	stopped.Store(true)
	examine("1.7672292e+09")
}

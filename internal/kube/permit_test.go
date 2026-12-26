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
	// allowNamedPort permits a port by its name. The test pod has no port with
	// a name, thus the policy does not permit warren. But some network plugins
	// open more ports, thus warren cannot exclude the policy.
	allowNamedPort = `{podSelector: {}, policyTypes: [Ingress], ingress: [{ports: [{port: metrics}]}]}`
	// allowRouter permits the pods of a namespace that has a label. The
	// namespace of warren does not have it.
	allowRouter = `{podSelector: {}, policyTypes: [Ingress], ingress: [{from: [{namespaceSelector: {matchLabels: {team: network}}}]}]}`
	// allowMonitoring permits the pods with a label that the pod of warren does
	// not have.
	allowMonitoring = `{podSelector: {}, policyTypes: [Ingress], ingress: [{from: [{namespaceSelector: {}, podSelector: {matchLabels: {app: prometheus}}}]}]}`
	// allowOthers permits each connection to each pod of the namespace that is
	// not the test pod.
	allowOthers = `{podSelector: {matchExpressions: [{key: warren.coderpunch.io/canary, operator: DoesNotExist}]}, policyTypes: [Ingress], ingress: [{}]}`

	// kataPolicy adds a policy with the class kata-sandbox to oneClass.
	kataPolicy = "  - {id: kata, name: Kata, scope: user, runtimeClassName: kata-sandbox}\n"

	notApplied = "THE CLUSTER DOES NOT APPLY NETWORK POLICIES"
	noTest     = "warren cannot test if the cluster applies network policies"
	applied    = "the cluster applies network policies"

	// The text of a test with no result has one of these two sentences.
	// samePolicies is for the policies of the last test with the proof.
	newPolicies  = "Each of them must not select the test pod, or must not permit warren"
	samePolicies = "An earlier test with the proof had the same policies, and the cluster refused warren"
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
		"the policy is gone":                      func(e *testEnv) { e.deletePolicy(name) },
		"the policy does not select the test pod": func(e *testEnv) { e.writePolicy(name, allowOthers) },
		"the policy permits a different namespace": func(e *testEnv) {
			e.writePolicy(name, `{podSelector: {}, policyTypes: [Ingress], ingress: [{from: [{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: monitoring}}}]}]}`)
		},
	}
	const problem = "the sandbox namespace " + testNamespace + " has network policies that can permit warren to connect to the test pod (platform-allow), thus the test has no result. " +
		newPolicies + ". To exclude the test pod, add the item {key: warren.coderpunch.io/canary, operator: DoesNotExist} to the matchExpressions of the podSelector. " +
		"If these policies do not permit warren, the cluster possibly does not apply network policies. " +
		"Refer to docs/isolation.md, section 4.5, for the other causes"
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
					// The record that tells how to accept a policy also tells
					// what an accepted policy must not permit.
					if strings.Contains(logs.String(), "must not permit warren to connect to the test pod of the network policies (docs/isolation.md, section 3.6)") == accepted {
						t.Errorf("accepted %v: log = %s", accepted, logs)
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
		"the exception for the test pod": allowOthers,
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
	// Warren knows some labels of its pod and of its namespace, until a test
	// gives it all labels.
	ownPod := []knownLabels{{set: inCluster.WarrenPodLabels}}
	ownNamespace := []knownLabels{{set: map[string]string{corev1.LabelMetadataName: inCluster.WarrenNamespace}}}
	check := func(t *testing.T, network NetworkConfig, source string, form string, rows []row) {
		t.Helper()
		c := canaryConnection{network: network, port: terminalPort, namespace: ownNamespace, pod: ownPod, testPod: []knownLabels{{set: pod, all: true}}}
		if source != "" {
			c.source = netip.MustParseAddr(source)
		}
		for _, r := range rows {
			np := &networkingv1.NetworkPolicy{Spec: policySpec(t, strings.Replace(form, "%", r.text, 1))}
			if got := c.permittedBy(np); got != r.want {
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
			// Only the network plugin knows these labels of the test pod.
			{`{podSelector: {matchLabels: {projectcalico.org/orchestrator: k8s}}, ingress: [{}]}`, true},
			{`{podSelector: {matchLabels: {pcns.kubernetes.io/metadata.name: warren-sandboxes}}, ingress: [{}]}`, true},
			{`{podSelector: {matchLabels: {io.cilium.k8s.namespace.labels.team: x}}, ingress: [{}]}`, true},
			{`{podSelector: {matchLabels: {projectcalico.org/orchestrator: k8s, app: database}}, ingress: [{}]}`, false},
			{`{podSelector: {matchLabels: {projectcalico.org/orchestrator: k8s}, matchExpressions: [{key: warren.coderpunch.io/canary, operator: DoesNotExist}]}, ingress: [{}]}`, false},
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
		// Warren read its pod, thus it knows each label of it.
		ownPod = []knownLabels{{set: map[string]string{"app.kubernetes.io/name": "warren", "pod-template-hash": "6f7d8c9b5"}, all: true}}
		check(t, inCluster, "10.1.2.3", peers, []row{
			{`{namespaceSelector: {}, podSelector: {matchLabels: {app.kubernetes.io/name: warren}}}`, true},
			{`{namespaceSelector: {}, podSelector: {matchLabels: {app: prometheus}}}`, false},
			{`{namespaceSelector: {}, podSelector: {matchExpressions: [{key: app, operator: Exists}]}}`, false},
			{`{namespaceSelector: {}, podSelector: {matchExpressions: [{key: app, operator: DoesNotExist}]}}`, true},
			{`{namespaceSelector: {}, podSelector: {matchExpressions: [{key: app, operator: NotIn, values: [prometheus]}]}}`, true},
			{`{namespaceSelector: {}, podSelector: {matchExpressions: [{key: pod-template-hash, operator: Exists}]}}`, true},
			{`{namespaceSelector: {}, podSelector: {matchExpressions: [{key: app, operator: Near}]}}`, true},
			{`{namespaceSelector: {matchLabels: {team: network}}, podSelector: {matchLabels: {app: prometheus}}}`, false},
			// Only the network plugin knows these labels.
			{`{namespaceSelector: {}, podSelector: {matchLabels: {projectcalico.org/serviceaccount: warren}}}`, true},
			{`{namespaceSelector: {}, podSelector: {matchLabels: {pcns.team: network}}}`, true},
			{`{namespaceSelector: {}, podSelector: {matchLabels: {pcsa.team: network}}}`, true},
			{`{namespaceSelector: {}, podSelector: {matchLabels: {io.cilium.k8s.policy.cluster: default}}}`, true},
			{`{namespaceSelector: {}, podSelector: {matchLabels: {io.kubernetes.pod.namespace: warren-system}}}`, true},
			{`{namespaceSelector: {}, podSelector: {matchLabels: {internal.antrea.io/service-account: warren}}}`, true},
			{`{namespaceSelector: {}, podSelector: {matchLabels: {projectcalico.org/serviceaccount: warren, app: prometheus}}}`, false},
		})
		// Warren also read its namespace.
		ownNamespace = []knownLabels{{set: map[string]string{corev1.LabelMetadataName: "warren-system", "team": "platform"}, all: true}}
		check(t, inCluster, "10.1.2.3", peers, []row{
			{`{namespaceSelector: {}}`, true},
			{`{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: warren-system}}}`, true},
			{`{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: monitoring}}}`, false},
			{`{namespaceSelector: {matchLabels: {team: platform}}}`, true},
			{`{namespaceSelector: {matchLabels: {team: network}}}`, false},
			{`{namespaceSelector: {matchLabels: {network.openshift.io/policy-group: ingress}}}`, false},
			{`{namespaceSelector: {matchExpressions: [{key: field.cattle.io/projectId, operator: Exists}]}}`, false},
			{`{namespaceSelector: {matchExpressions: [{key: field.cattle.io/projectId, operator: DoesNotExist}]}}`, true},
			{`{namespaceSelector: {matchExpressions: [{key: team, operator: NotIn, values: [network]}]}}`, true},
			{`{namespaceSelector: {matchExpressions: [{key: team, operator: Near}]}}`, true},
			{`{namespaceSelector: {matchLabels: {team: platform}}, podSelector: {matchLabels: {app: prometheus}}}`, false},
			{`{namespaceSelector: {matchLabels: {team: platform}}, podSelector: {matchLabels: {app.kubernetes.io/name: warren}}}`, true},
			// Only the network plugin knows these labels.
			{`{namespaceSelector: {matchLabels: {projectcalico.org/name: warren-system}}}`, true},
			{`{namespaceSelector: {matchExpressions: [{key: projectcalico.org/name, operator: Exists}]}}`, true},
			{`{namespaceSelector: {matchLabels: {projectcalico.org/name: warren-system, team: network}}}`, false},
			{`{namespaceSelector: {matchLabels: {projectcalico.org/name: warren-system}}, podSelector: {matchLabels: {app: prometheus}}}`, false},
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
	if got := newTestEnv(t, nil).m.canarySource("127.0.0.1:8000"); got != netip.MustParseAddr("127.0.0.1") {
		t.Errorf("source address of a new manager = %v, want 127.0.0.1", got)
	}
}

// A network plugin applies a change some seconds later. A policy that goes
// away, changes, or comes during step 2 possibly permitted the connections.
func TestPolicyThatChangesDuringTheSecondStep(t *testing.T) {
	cases := map[string]struct {
		before string
		change func(e *testEnv)
		names  string
	}{
		"goes away": {allowAll, func(e *testEnv) { e.deletePolicy("platform-allow") }, "platform-allow"},
		"changes":   {allowAll, func(e *testEnv) { e.writePolicy("platform-allow", allowNamespace) }, "platform-allow"},
		"comes":     {"", func(e *testEnv) { e.writePolicy("platform-allow", allowAll) }, "platform-allow"},
		"a different policy comes": {allowAll, func(e *testEnv) {
			e.deletePolicy("platform-allow")
			e.writePolicy("platform-b", allowAll)
		}, "platform-allow, platform-b"},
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
			if problem := e.m.classProblem(""); !strings.Contains(problem, "("+c.names+"), thus the test has no result") {
				t.Errorf("problem = %q, want the names %s", problem, c.names)
			}
		})
	}
}

// The first list of the test is from the time before the delete of the policy
// of the test pod. A policy that goes away at the time of that delete is thus
// in the list, and a network plugin possibly applies it for some seconds.
func TestPolicyThatGoesAwayWithThePolicyOfTheTestPod(t *testing.T) {
	e, _ := canaryEnv(t, func(int32) error { return nil })
	e.writePolicy("platform-allow", allowAll)
	e.client.PrependReactor("delete", "networkpolicies", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if canaryName.MatchString(a.(k8stesting.DeleteAction).GetName()) {
			// The policy is gone at the second such request.
			_ = e.client.Tracker().Delete(policyResource, testNamespace, "platform-allow")
		}
		return false, nil, nil
	})
	e.m.setEnforcement(enforcementProven)
	e.m.examineEnforcement(context.Background(), "")
	got, problem := e.m.enforcementOf(""), e.m.classProblem("")
	if _, ok := e.networkPolicies()["platform-allow"]; ok || got != enforcementProven || !strings.Contains(problem, "(platform-allow)") {
		t.Errorf("result = %d, problem %q, want the proof and the name of the policy", got, problem)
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
// policy permitted the connections. The class keeps its proof, and its next
// test comes in 15 minutes. A refused connection needs no list.
func TestNetworkTestThatCannotListThePolicies(t *testing.T) {
	const failed = "list the network policies in the middle of the test: etcd timeout"
	cases := map[string]struct {
		list    int32
		stopped bool
		policy  string
		problem string
		wait    time.Duration
	}{
		"first list, refused connections":    {1, false, "", "", time.Hour},
		"first list, successful connections": {1, true, "", failed, 15 * time.Minute},
		"first list, and the second list has a policy": {1, false, allowAll,
			"(platform-allow), thus the test has no result", 15 * time.Minute},
		// The first list possibly had a different policy.
		"first list, and the second list has a policy of the proof": {1, true, allowNamedPort, failed, 15 * time.Minute},
		"second list": {2, true, "", failed, 15 * time.Minute},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			e, stopped, _ := stoppablePlugin(t, nil)
			if c.policy != "" {
				e.writePolicy("platform-allow", c.policy)
			}
			e.m.examineEnforcement(ctx, "")
			e.m.setEnforcement(enforcementProven)
			stopped.Store(c.stopped)
			e.failPolicyLists(c.list)
			e.m.examineEnforcement(ctx, "")
			r, _ := e.m.classRecord("")
			if r.result != enforcementProven || !strings.Contains(r.problem, c.problem) || c.problem == "" && r.problem != "" {
				t.Errorf("result = %d, problem %q, want %d and %q", r.result, r.problem, enforcementProven, c.problem)
			}
			if wait := r.due.Sub(e.clock.Now()); wait != c.wait {
				t.Errorf("next test after %v, want %v", wait, c.wait)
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
	if r, _ := e.m.classRecord(""); r.due.Sub(e.clock.Now()) != 15*time.Minute {
		t.Errorf("next test after %v, want 15 minutes", r.due.Sub(e.clock.Now()))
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

// label gives an object of warren a label on the simulated cluster, also for its
// network plugin. An empty value removes the label. The change is not a request,
// thus failReads does not count it.
func (e *testEnv) label(resource, namespace, name, key, value string) {
	e.t.Helper()
	gvr := corev1.SchemeGroupVersion.WithResource(resource)
	obj, err := e.client.Tracker().Get(gvr, namespace, name)
	if err != nil {
		e.t.Fatal(err)
	}
	obj = obj.DeepCopyObject()
	labels := obj.(metav1.Object).GetLabels()
	if labels[key] = value; value == "" {
		delete(labels, key)
	}
	if err := e.client.Tracker().Update(gvr, obj, namespace); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testEnv) labelNamespace(key, value string) {
	e.t.Helper()
	e.label("namespaces", "", "warren-system", key, value)
}

func (e *testEnv) labelPod(key, value string) {
	e.t.Helper()
	e.label("pods", "warren-system", "warren-1", key, value)
}

// failReads makes the reads of an object with these numbers fail, or each read
// if there is no number. The numbers start at 1 for the next read.
func (e *testEnv) failReads(resource, name string, numbers ...int32) {
	var n atomic.Int32
	e.client.PrependReactor("get", resource, func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.(k8stesting.GetAction).GetName() != name || len(numbers) > 0 && !slices.Contains(numbers, n.Add(1)) {
			return false, nil, nil
		}
		return true, nil, apierrors.NewForbidden(corev1.Resource(resource), name, errors.New("no permission"))
	})
}

// Many platforms put a policy into each namespace for their router: it permits
// the namespaces with one label. Warren reads the labels of its namespace, thus
// it knows if the policy permits it. Such a policy does not hide a network
// plugin that stopped. After a new label, the policy permits warren, and the
// test has no result.
func TestPolicyForANamespaceLabel(t *testing.T) {
	ctx := context.Background()
	stop := func(_ *testEnv, stopped *atomic.Bool) { stopped.Store(true) }
	cases := map[string]struct {
		// label is true if the namespace has the label at the start of the
		// last test. start runs before that test, and during runs in its
		// second step.
		label         bool
		start, during func(e *testEnv, stopped *atomic.Bool)
		result        int32
	}{
		"the network plugin stopped": {false, stop, nil, enforcementAbsent},
		"the network plugin stopped, and the namespace does not have the key": {false, func(e *testEnv, stopped *atomic.Bool) {
			e.labelNamespace("team", "")
			stopped.Store(true)
		}, nil, enforcementAbsent},
		"the namespace has the label":            {true, nil, nil, enforcementProven},
		"the namespace gets the label in step 2": {false, nil, func(e *testEnv, _ *atomic.Bool) { e.labelNamespace("team", "network") }, enforcementProven},
		"the namespace gets the label in step 2, and warren cannot read it": {false, func(e *testEnv, _ *atomic.Bool) {
			e.failReads("namespaces", "warren-system", 2)
		}, func(e *testEnv, _ *atomic.Bool) { e.labelNamespace("team", "network") }, enforcementProven},
		"the namespace loses the label in step 2": {true, stop, func(e *testEnv, _ *atomic.Bool) { e.labelNamespace("team", "") }, enforcementProven},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var during func()
			e, stopped, logs := stoppablePlugin(t, func(_ *testEnv, ownPolicy bool) {
				if change := during; change != nil && !ownPolicy {
					during = nil
					change()
				}
			})
			e.writePolicy("router", allowRouter)
			e.m.examineEnforcement(ctx, "")
			if got, problem := e.m.enforcementOf(""), e.m.classProblem(""); got != enforcementProven || problem != "" {
				t.Fatalf("no proof on a cluster that applies network policies: %q", problem)
			}
			if c.label {
				e.labelNamespace("team", "network")
			}
			if c.start != nil {
				c.start(e, stopped)
			}
			if c.during != nil {
				during = func() { c.during(e, stopped) }
			}
			e.m.examineEnforcement(ctx, "")

			got, problem := e.m.enforcementOf(""), e.m.classProblem("")
			if got != c.result || during != nil {
				t.Errorf("result = %d, problem %q, want %d", got, problem, c.result)
			}
			if named := strings.Contains(problem, "(router)") && strings.Contains(problem, newPolicies); named != (c.result == enforcementProven) {
				t.Errorf("problem = %q", problem)
			}
			if stops := strings.Contains(logs.String(), notApplied); stops != (c.result == enforcementAbsent) {
				t.Errorf("result %d, but the log has the text %q: %v", got, notApplied, stops)
			}
		})
	}
}

// Warren cannot exclude some policies, but the test with the proof shows that
// such a policy does not permit warren. Then the connections of a test are
// successful with the same policy. Warren cannot know if the network plugin
// stopped. One different cause is a network plugin that applied the policy late.
// If warren cannot read its namespace or its pod, a new label is one more cause.
// Thus the test has no result, and each class keeps its result, also a class with
// no proof. The text and the log level tell the administrator to examine the
// network plugin. When the policy does not select the test pod, the next test
// has the correct result.
func TestPolicyOfAnEarlierProof(t *testing.T) {
	const kata = "kata-sandbox"
	text := func(different, end string) string {
		return "the sandbox namespace " + testNamespace + " has network policies that can permit warren to connect to the test pod (router), thus the test has no result. " +
			samePolicies + ". Thus examine the network plugin first: the cluster possibly does not apply network policies. " +
			"A different cause is, for example, " + different + ". To get a result, exclude the test pod from these policies: " +
			"add the item {key: warren.coderpunch.io/canary, operator: DoesNotExist} to the matchExpressions of the podSelector. " +
			"Refer to docs/isolation.md, section 4.5, for the other causes" + end
	}
	hidden := text("a new label that warren cannot read", ". Warren does not know all its labels, thus these names can include a policy that does not permit warren: "+
		`read the namespace of warren: namespaces "warren-system" is forbidden: no permission`)
	stop := func(_ *testEnv, stopped *atomic.Bool) { stopped.Store(true) }
	causes := map[string]struct {
		policy  string
		hide    bool
		start   func(e *testEnv, stopped *atomic.Bool)
		problem string
		result  int32
	}{
		"the network plugin stopped":                                       {allowNamedPort, false, stop, text("a policy that the network plugin applied only after that test", ""), enforcementAbsent},
		"the network plugin stopped, and warren cannot read its namespace": {allowRouter, true, stop, hidden, enforcementAbsent},
		"the namespace of warren has the new label, and warren cannot read it": {allowRouter, true,
			func(e *testEnv, _ *atomic.Bool) { e.labelNamespace("team", "network") }, hidden, enforcementProven},
	}
	for name, c := range causes {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			e, stopped, logs := stoppablePlugin(t, nil)
			e.usePolicies(oneClass + kataPolicy)
			if c.hide {
				e.failReads("namespaces", "warren-system")
			}
			e.writePolicy("router", c.policy)
			e.m.examineEnforcement(ctx, "")
			if ready, lines := e.m.Readiness(); !ready || !slices.Equal(lines, []string{"ok", "the test of the network policies is not complete (runtime class kata-sandbox)"}) {
				t.Fatalf("no proof on a cluster that applies network policies: %v %q", ready, lines)
			}
			e.acquire(userRef("alice")).Release()

			c.start(e, stopped)
			for range 2 {
				e.m.examineEnforcement(ctx, "")
				e.m.examineEnforcement(ctx, kata)
			}
			if ready, lines := e.m.Readiness(); !ready || !slices.Equal(lines, []string{"ok", "the last test of the network policies had no result: " + c.problem,
				"the test of the network policies is not complete: " + c.problem + " (runtime class kata-sandbox)"}) {
				t.Errorf("Readiness = %v %q", ready, lines)
			}
			r := logRecords(t, logs, noTest)
			if len(r) != 2 || r[0]["runtime_class"] != "" || r[1]["runtime_class"] != kata {
				t.Errorf("records = %v, want one for each class", r)
			}
			for _, record := range r {
				if record["level"] != "ERROR" || record["error"] != c.problem {
					t.Errorf("record = %v, want the level ERROR and the name of the policy", record)
				}
			}
			if strings.Contains(logs.String(), notApplied) {
				t.Error("warren told the administrator to install a network plugin")
			}
			e.acquire(userRef("alice")).Release()

			e.writePolicy("router", allowOthers)
			for _, class := range []string{"", kata} {
				e.m.examineEnforcement(ctx, class)
				if got, problem := e.m.enforcementOf(class), e.m.classProblem(class); got != c.result || problem != "" {
					t.Errorf("class %q after the correction: result = %d, problem %q, want %d", class, got, problem, c.result)
				}
			}
		})
	}
}

// A rule for a label that the pod of warren does not have does not hide a network
// plugin that stopped: warren reads its own pod in each test. Many monitoring
// systems have such a policy. When warren cannot read its pod, it cannot exclude
// the policy, and the text tells why. The test needs the labels from two times,
// thus this also applies when only one of the two reads fails.
func TestPolicyForAPodLabelOfADifferentProgram(t *testing.T) {
	ctx := context.Background()
	const forbidden = `read the pod of warren: pods "warren-1" is forbidden: no permission`
	cases := map[string]struct {
		// before runs at the start, and last runs before the last test.
		before, last func(e *testEnv)
		// cause is empty if warren finds that the network plugin stopped.
		cause string
	}{
		"warren reads its pod":  {},
		"no permission":         {before: func(e *testEnv) { e.failReads("pods", "warren-1") }, cause: forbidden},
		"the first read fails":  {last: func(e *testEnv) { e.failReads("pods", "warren-1", 1) }, cause: forbidden},
		"the second read fails": {last: func(e *testEnv) { e.failReads("pods", "warren-1", 2) }, cause: forbidden},
		"the first read fails, and then the read of the namespace": {last: func(e *testEnv) {
			e.failReads("pods", "warren-1", 1)
			e.failReads("namespaces", "warren-system", 2)
		}, cause: forbidden + `, read the namespace of warren: namespaces "warren-system" is forbidden: no permission`},
		"no name of the pod":       {before: func(e *testEnv) { e.m.cfg.Network.WarrenPodName = "" }, cause: "the configuration does not have the name of the pod of warren"},
		"a label of the pod stays": {last: func(e *testEnv) { e.labelPod("version", "2") }},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e, stopped, logs := stoppablePlugin(t, nil)
			if c.before != nil {
				c.before(e)
			}
			e.writePolicy("monitoring", allowMonitoring)
			e.m.examineEnforcement(ctx, "")
			if got := e.m.enforcementOf(""); got != enforcementProven {
				t.Fatalf("no proof on a cluster that applies network policies: %q", e.m.classProblem(""))
			}
			if c.last != nil {
				c.last(e)
			}
			stopped.Store(true)
			e.m.examineEnforcement(ctx, "")
			got, problem := e.m.enforcementOf(""), e.m.classProblem("")
			if c.cause == "" {
				if got != enforcementAbsent || problem != "" || !strings.Contains(logs.String(), notApplied) {
					t.Errorf("result = %d, problem %q: warren did not find that the network plugin stopped", got, problem)
				}
				return
			}
			if why := "Warren does not know all its labels, thus these names can include a policy that does not permit warren: " + c.cause; got != enforcementProven ||
				!strings.Contains(problem, "(monitoring)") || !strings.HasSuffix(problem, why) {
				t.Errorf("result = %d, problem %q, want the proof, the name of the policy, and the cause %q", got, problem, why)
			}
		})
	}
}

// After a read that fails, warren knows only some of its labels. A policy that
// these labels exclude does not hide a network plugin that stopped. For each
// other policy, the text has the cause of each read that failed.
func TestPolicyAfterAReadThatFails(t *testing.T) {
	ctx := context.Background()
	const (
		namespaceCause = `read the namespace of warren: namespaces "warren-system" is forbidden: no permission`
		podCause       = `read the pod of warren: pods "warren-1" is forbidden: no permission`
	)
	cases := map[string]struct {
		namespace, pod bool
		peer           string
		// cause is empty if warren finds that the network plugin stopped.
		cause string
	}{
		"namespace, and a policy for a different name":      {true, false, `{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: monitoring}}}`, ""},
		"namespace, and a policy for a pod label":           {true, false, `{namespaceSelector: {}, podSelector: {matchLabels: {app: prometheus}}}`, ""},
		"namespace, and a policy for a namespace label":     {true, false, `{namespaceSelector: {matchLabels: {team: network}}}`, namespaceCause},
		"pod, and a policy for a different name of a pod":   {false, true, `{namespaceSelector: {}, podSelector: {matchLabels: {app.kubernetes.io/name: prometheus}}}`, ""},
		"pod, and a policy for a namespace label":           {false, true, `{namespaceSelector: {matchLabels: {router: "true"}}}`, ""},
		"the two, and a policy for a label of each of them": {true, true, `{namespaceSelector: {matchLabels: {team: network}}, podSelector: {matchLabels: {app: prometheus}}}`, namespaceCause + ", " + podCause},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e, stopped, _ := stoppablePlugin(t, nil)
			if c.namespace {
				e.failReads("namespaces", "warren-system")
			}
			if c.pod {
				e.failReads("pods", "warren-1")
			}
			e.writePolicy("platform", `{podSelector: {}, policyTypes: [Ingress], ingress: [{from: [`+c.peer+`]}]}`)
			e.m.examineEnforcement(ctx, "")
			if got := e.m.enforcementOf(""); got != enforcementProven {
				t.Fatalf("no proof on a cluster that applies network policies: %q", e.m.classProblem(""))
			}
			stopped.Store(true)
			e.m.examineEnforcement(ctx, "")
			got, problem := e.m.enforcementOf(""), e.m.classProblem("")
			if c.cause == "" {
				if got != enforcementAbsent || problem != "" {
					t.Errorf("result = %d, problem %q: warren did not find that the network plugin stopped", got, problem)
				}
				return
			}
			if got != enforcementProven || !strings.Contains(problem, "(platform)") || !strings.HasSuffix(problem, "that does not permit warren: "+c.cause) {
				t.Errorf("result = %d, problem %q, want the proof, the name of the policy, and the cause %q", got, problem, c.cause)
			}
		})
	}
}

// The labels of the pod of warren can change at each time. A policy for a new
// label permits warren, and the network plugin is correct. The test has no
// result, also when the label comes or goes away in step 2.
func TestNewLabelOfThePodOfWarren(t *testing.T) {
	ctx := context.Background()
	add := func(e *testEnv) { e.labelPod("app", "prometheus") }
	cases := map[string]struct {
		// first runs before the last test, and during runs in its second step.
		first, during func(e *testEnv)
		// late is true if the network plugin does not apply the change in the
		// last test.
		late bool
	}{
		"before the test": {first: add},
		"in step 2":       {during: add},
		// The labels of the first read are old.
		"in step 2, and the second read fails": {first: func(e *testEnv) { e.failReads("pods", "warren-1", 2) }, during: add},
		"the label goes away in step 2":        {first: add, during: func(e *testEnv) { e.labelPod("app", "") }, late: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var during func(e *testEnv)
			e, stopped, logs := stoppablePlugin(t, func(e *testEnv, ownPolicy bool) {
				if change := during; change != nil && !ownPolicy {
					during = nil
					change(e)
				}
			})
			e.writePolicy("monitoring", allowMonitoring)
			e.m.examineEnforcement(ctx, "")
			if got, problem := e.m.enforcementOf(""), e.m.classProblem(""); got != enforcementProven || problem != "" {
				t.Fatalf("no proof on a cluster that applies network policies: %q", problem)
			}
			if c.first != nil {
				c.first(e)
			}
			stopped.Store(c.late)
			during = c.during
			e.m.examineEnforcement(ctx, "")
			if during != nil {
				t.Error("the change did not come in step 2")
			}
			if got, problem := e.m.enforcementOf(""), e.m.classProblem(""); got != enforcementProven || !strings.Contains(problem, "(monitoring)") || !strings.Contains(problem, newPolicies) {
				t.Errorf("result = %d, problem %q, want the proof, the name of the policy, and %q", got, problem, newPolicies)
			}
			if strings.Contains(logs.String(), notApplied) {
				t.Error("warren told the administrator to install a network plugin")
			}
		})
	}
}

// Two of these can change in step 2: a policy, the labels of the namespace of
// warren, and the labels of its pod. A policy then permits warren only with labels
// of two different times. The network plugin is correct, thus the test has no
// result.
func TestTwoChangesInTheSameTest(t *testing.T) {
	ctx := context.Background()
	const name = "platform"
	notWith := func(label string) string {
		return `{podSelector: {}, policyTypes: [Ingress], ingress: [{from: [{namespaceSelector: {matchExpressions: [{key: ` + label + `, operator: NotIn, values: [restricted]}]}}]}]}`
	}
	cases := map[string]struct {
		// start runs before the last test. It does not permit warren. In the
		// second step of that test, first runs after the first connection, and
		// last after the last one.
		start, first, last func(e *testEnv)
	}{
		"the namespace gets a label, and the policy goes away": {
			start: func(e *testEnv) { e.writePolicy(name, allowRouter) },
			first: func(e *testEnv) { e.labelNamespace("team", "network") },
			last:  func(e *testEnv) { e.deletePolicy(name) },
		},
		"a policy comes, and the namespace loses the label": {
			start: func(e *testEnv) { e.labelNamespace("team", "network") },
			first: func(e *testEnv) { e.writePolicy(name, allowRouter) },
			last:  func(e *testEnv) { e.labelNamespace("team", "") },
		},
		"the pod gets a label, and the policy changes": {
			start: func(e *testEnv) { e.writePolicy(name, allowMonitoring) },
			first: func(e *testEnv) { e.labelPod("app", "prometheus") },
			last:  func(e *testEnv) { e.writePolicy(name, allowNamespace) },
		},
		"a policy comes, and the pod loses the label": {
			start: func(e *testEnv) { e.labelPod("app", "prometheus") },
			first: func(e *testEnv) { e.writePolicy(name, allowMonitoring) },
			last:  func(e *testEnv) { e.labelPod("app", "") },
		},
		// The policy permits warren only between the two changes.
		"the pod gets a label, and the namespace loses a label": {
			start: func(e *testEnv) {
				e.labelNamespace("team", "network")
				e.writePolicy(name, `{podSelector: {}, policyTypes: [Ingress], ingress: [{from: [{namespaceSelector: {matchLabels: {team: network}}, podSelector: {matchLabels: {app: prometheus}}}]}]}`)
			},
			first: func(e *testEnv) { e.labelPod("app", "prometheus") },
			last:  func(e *testEnv) { e.labelNamespace("team", "") },
		},
		"a label gets a new name in the policy and then in the namespace": {
			start: func(e *testEnv) { e.labelNamespace("access", "restricted"); e.writePolicy(name, notWith("access")) },
			first: func(e *testEnv) { e.writePolicy(name, notWith("tier")) },
			last:  func(e *testEnv) { e.labelNamespace("tier", "restricted"); e.labelNamespace("access", "") },
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			connections := -1
			e, _, logs := stoppablePlugin(t, func(e *testEnv, ownPolicy bool) {
				if connections < 0 || ownPolicy {
					return
				}
				switch connections++; connections {
				case 1:
					c.first(e)
				case canaryAttempts:
					c.last(e)
				}
			})
			c.start(e)
			e.m.examineEnforcement(ctx, "")
			if got, problem := e.m.enforcementOf(""), e.m.classProblem(""); got != enforcementProven || problem != "" {
				t.Fatalf("no proof on a cluster that applies network policies: %q", problem)
			}
			connections = 0
			e.m.examineEnforcement(ctx, "")
			if connections != canaryAttempts {
				t.Errorf("%d connections in step 2, want %d: a change did not come", connections, canaryAttempts)
			}
			if got, problem := e.m.enforcementOf(""), e.m.classProblem(""); got != enforcementProven || !strings.Contains(problem, "(platform)") || !strings.Contains(problem, newPolicies) {
				t.Errorf("result = %d, problem %q, want the proof, the name of the policy, and %q", got, problem, newPolicies)
			}
			if strings.Contains(logs.String(), notApplied) {
				t.Error("warren told the administrator to install a network plugin")
			}
		})
	}
}

// A network plugin can give labels of its own to a namespace and to a pod, and
// the objects of the Kubernetes API do not have them. A policy for such a label
// can select the test pod or permit warren, and warren cannot know it. The
// network plugin of this cluster is correct, thus the test has no result.
func TestPolicyForALabelOfTheNetworkPlugin(t *testing.T) {
	ctx := context.Background()
	for _, policy := range []string{
		`podSelector: {}, ingress: [{from: [{namespaceSelector: {matchLabels: {projectcalico.org/name: warren-system}}}]}]`,
		`podSelector: {}, ingress: [{from: [{namespaceSelector: {matchExpressions: [{key: projectcalico.org/name, operator: In, values: [monitoring, warren-system]}]}}]}]`,
		`podSelector: {}, ingress: [{from: [{namespaceSelector: {}, podSelector: {matchLabels: {projectcalico.org/serviceaccount: warren}}}]}]`,
		`podSelector: {matchLabels: {projectcalico.org/orchestrator: k8s}}, ingress: [{}]`,
	} {
		e, _, logs := stoppablePlugin(t, nil)
		e.m.examineEnforcement(ctx, "")
		if got := e.m.enforcementOf(""); got != enforcementProven {
			t.Fatalf("no proof on a cluster that applies network policies: %q", e.m.classProblem(""))
		}
		e.writePolicy("platform", `{policyTypes: [Ingress], `+policy+`}`)
		e.m.examineEnforcement(ctx, "")
		if got, problem := e.m.enforcementOf(""), e.m.classProblem(""); got != enforcementProven || !strings.Contains(problem, "(platform)") {
			t.Errorf("%s: result = %d, problem %q, want the proof and the name of the policy", policy, got, problem)
		}
		if strings.Contains(logs.String(), notApplied) {
			t.Errorf("%s: warren told the administrator to install a network plugin", policy)
		}
	}
}

// Warren is not a pod of the cluster, and only its address can permit it. It
// needs no labels, thus the text says nothing about them.
func TestPolicyForAWarrenOutsideTheCluster(t *testing.T) {
	ctx := context.Background()
	e, _, _ := stoppablePlugin(t, nil)
	e.m.cfg.Network = NetworkConfig{IngressCIDRs: []string{"192.0.2.0/24"}}
	e.m.canarySource = func(string) netip.Addr { return netip.MustParseAddr("192.0.2.7") }
	e.client.PrependReactor("get", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetNamespace() != testNamespace {
			t.Errorf("warren read a pod of the namespace %q", a.GetNamespace())
		}
		return false, nil, nil
	})
	e.m.setEnforcement(enforcementProven)
	e.writePolicy("platform", allowAll)
	e.m.examineEnforcement(ctx, "")
	if got, problem := e.m.enforcementOf(""), e.m.classProblem(""); got != enforcementProven || !strings.Contains(problem, "(platform)") || strings.Contains(problem, "Warren does not know") {
		t.Errorf("result = %d, problem %q, want the proof, the name of the policy, and nothing about the labels", got, problem)
	}
}

// The text about an earlier proof is only for the same policies, and for the
// same address and the same labels of warren. With a different policy, address,
// or label, the policy is the probable cause: the network plugin stops in each
// of these tests, but warren cannot know it.
func TestPoliciesOfTheLastProof(t *testing.T) {
	ctx := context.Background()
	noResult := func(e *testEnv) {
		var refused atomic.Bool
		e.refuseCanary(&refused, "exceeded quota")
		refused.Store(true)
		e.m.examineEnforcement(ctx, "")
		refused.Store(false)
	}
	cases := map[string]struct {
		// change runs after the test with the proof, and during runs in step 2
		// of the last test.
		change, during func(e *testEnv)
		names          string
		same           bool
	}{
		"a new label of the policy": {change: func(e *testEnv) {
			policies := e.client.NetworkingV1().NetworkPolicies(testNamespace)
			np, err := policies.Get(ctx, "router", metav1.GetOptions{})
			if err == nil {
				np.Labels = map[string]string{"a": "b"}
				_, err = policies.Update(ctx, np, metav1.UpdateOptions{})
			}
			if err != nil {
				e.t.Fatal(err)
			}
		}, names: "router", same: true},
		"different rules":                 {change: func(e *testEnv) { e.writePolicy("router", allowAll) }, names: "router"},
		"different rules during the test": {during: func(e *testEnv) { e.writePolicy("router", allowAll) }, names: "router"},
		"a new policy":                    {change: func(e *testEnv) { e.writePolicy("platform-allow", allowAll) }, names: "platform-allow, router"},
		"the same name": {change: func(e *testEnv) {
			e.deletePolicy("router")
			e.writePolicy("router", allowNamedPort)
		}, names: "router"},
		"a new label of the namespace of warren":        {change: func(e *testEnv) { e.labelNamespace("team", "network") }, names: "router"},
		"a new label of that namespace during the test": {during: func(e *testEnv) { e.labelNamespace("team", "network") }, names: "router"},
		"a new label that goes away during the test": {change: func(e *testEnv) { e.labelNamespace("tier", "web") },
			during: func(e *testEnv) { e.labelNamespace("tier", "") }, names: "router"},
		"a new label of the pod of warren":                 {change: func(e *testEnv) { e.labelPod("version", "2") }, names: "router"},
		"a new label of the pod of warren during the test": {during: func(e *testEnv) { e.labelPod("version", "2") }, names: "router"},
		"a different address of warren": {change: func(e *testEnv) {
			e.m.canarySource = func(string) netip.Addr { return netip.MustParseAddr("10.1.2.4") }
		}, names: "router"},
		// The namespace has no label that warren cannot read now.
		"a policy that warren excluded in that test, but not now": {change: func(e *testEnv) {
			e.writePolicy("router", allowRouter)
			e.labelNamespace("team", "")
			e.m.examineEnforcement(ctx, "")
			e.failReads("namespaces", "warren-system")
		}, names: "router"},
		// Only a test with the proof and with its first list changes the record.
		"a test with no result": {change: noResult, names: "router", same: true},
		"a proof with no list": {change: func(e *testEnv) {
			e.failPolicyLists(1)
			e.m.examineEnforcement(ctx, "")
		}, names: "router", same: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var during func(e *testEnv)
			e, stopped, logs := stoppablePlugin(t, func(e *testEnv, ownPolicy bool) {
				if change := during; change != nil && !ownPolicy {
					during = nil
					change(e)
				}
			})
			e.m.canarySource = func(string) netip.Addr { return netip.MustParseAddr("10.1.2.3") }
			e.writePolicy("router", allowNamedPort)
			e.m.examineEnforcement(ctx, "")
			if c.change != nil {
				c.change(e)
			}
			if e.m.enforcementOf("") != enforcementProven {
				t.Fatalf("no proof on a cluster that applies network policies: %q", e.m.classProblem(""))
			}
			stopped.Store(true)
			during = c.during
			e.m.examineEnforcement(ctx, "")

			text, level := newPolicies, "WARN"
			if c.same {
				text, level = samePolicies, "ERROR"
			}
			if got, problem := e.m.enforcementOf(""), e.m.classProblem(""); got != enforcementProven || !strings.Contains(problem, "("+c.names+")") || !strings.Contains(problem, text) {
				t.Errorf("result = %d, problem %q, want the proof, the name %s, and %q", got, problem, c.names, text)
			}
			if r := logRecords(t, logs, noTest); len(r) == 0 || r[len(r)-1]["level"] != level {
				t.Errorf("records = %v, want the level %s in the last one", r, level)
			}
		})
	}
}

// The connections of step 2 also fail when the test pod goes away, or when
// warren can open no connection. That test has no proof, and it does not show
// that a policy does not permit warren.
func TestPoliciesOfATestWithNoProof(t *testing.T) {
	ctx := context.Background()
	cases := map[string]struct {
		// start runs after the first connection of step 2.
		start   func(e *testEnv)
		problem string
	}{
		"the test pod goes away": {func(e *testEnv) { e.endTermination(e.canaries()[0].Name) }, "read the test pod in the middle of the test"},
		"warren can open no connection": {func(e *testEnv) {
			e.m.cfg.Dial = func(context.Context, string) error { return errTimeout }
		}, "it also failed with the policy again"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			started := false
			e, _, _ := stoppablePlugin(t, func(e *testEnv, ownPolicy bool) {
				if !ownPolicy && !started {
					started = true
					c.start(e)
				}
			})
			dial := e.m.cfg.Dial
			e.writePolicy("platform-allow", allowAll)
			e.m.examineEnforcement(ctx, "")
			if problem := e.m.classProblem(""); !strings.Contains(problem, c.problem) {
				t.Fatalf("problem = %q, want %q", problem, c.problem)
			}
			e.m.cfg.Dial = dial
			e.m.examineEnforcement(ctx, "")
			if problem := e.m.classProblem(""); !strings.Contains(problem, "(platform-allow)") || !strings.Contains(problem, newPolicies) {
				t.Errorf("problem = %q, want the name of the policy and %q", problem, newPolicies)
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
	if got, problem := e.m.enforcementOf(""), e.m.classProblem(""); got != enforcementProven || !strings.Contains(problem, "(platform-allow)") || !strings.Contains(problem, newPolicies) {
		t.Errorf("result = %d, problem %q, want the proof, the name of the policy, and %q", got, problem, newPolicies)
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

// After each test in which a policy possibly permitted warren, a class with
// the proof gets its next test in 15 minutes. The wait is not one hour,
// because the network plugin possibly stopped. A shorter interval stays. A
// class with no proof keeps its wait of one minute. The time of a different
// class does not change.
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
		for range 3 {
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
}

// The readiness page has a line for a class with the proof whose last test
// had no result, for each cause. The status stays "ready". A class with the
// result "not applied" keeps its text and gets the cause. A test with a result
// removes the cause.
func TestReadinessAfterATestWithNoResult(t *testing.T) {
	const class = "kata-sandbox"
	ctx := context.Background()
	var ignores, refused atomic.Bool
	e := classEnv(t, oneClass+kataPolicy, func(int32) error {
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
// applied". A test with no result does not change it. A class with no such
// test, or a class that is not in the list, has no series.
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
	// A test of a class that went out of the list ends.
	m.examineEnforcement(ctx, "gvisor")
	examine("1.7672292e+09")
	if n := strings.Count(metricsText(reg), "warren_network_test_last_result_timestamp_seconds{"); n != 1 {
		t.Errorf("series = %d, want 1", n)
	}
}

package kube

import (
	"context"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8slabels "k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// Network policies only add permissions. A NetworkPolicy object of a
// different owner can permit the connections of step 2 of the test of the
// network plugin (refer to canary.go). They are then successful on a correct
// cluster, and the test has no result. This file answers two questions: can a
// policy permit warren, and did a policy of the sandbox namespace possibly
// permit the connections of a test?
//
// Warren reads the labels of its namespace and of its pod in each test. But it
// does not know how each network plugin reads a rule, and one of these reads
// can fail. A policy that warren cannot exclude counts as a policy that can
// permit warren. The result "the cluster does not apply network policies" stops
// all sandboxes of a runtime class. Thus the connections must have no other
// cause that warren can see.

// meshPorts are the TCP ports on which the proxy of a service mesh accepts
// the connections for all ports of a pod: Istio in the ambient mode, and
// Linkerd. A rule for such a port can also permit the connection of warren.
var meshPorts = []int32{15008, 4143}

// pluginLabels are the prefixes of the labels that a network plugin gives to a
// namespace or to a pod in its own memory: Calico (the first three), Cilium, and
// Antrea. A policy can use such a label, for example projectcalico.org/name. But
// the objects of the Kubernetes API do not have it, thus warren never knows it.
// With pcns. and pcsa., Calico gives a pod the labels of its namespace and of its
// service account.
var pluginLabels = []string{"projectcalico.org/", "pcns.", "pcsa.", "io.cilium.k8s.", "io.kubernetes.pod.", "internal.antrea.io/"}

// knownLabels has the labels of an object that warren knows from one read.
type knownLabels struct {
	set map[string]string
	// all is false if the object can have more labels. The labels of
	// pluginLabels do not count.
	all bool
}

// canaryConnection has the properties of the connection of warren to the test
// pod that a network policy can compare.
type canaryConnection struct {
	// network has the namespace of warren and the networks of IngressCIDRs.
	network NetworkConfig
	// namespace and pod have the labels of the namespace and of the pod of
	// warren, and testPod has the labels of the test pod. The labels can change
	// during a test. There is one item for each time at which warren read them.
	namespace, pod, testPod []knownLabels
	// source is the address from which warren connects. It is not valid if
	// warren cannot find that address.
	source netip.Addr
	// port is the TCP port of the test pod.
	port int32
}

// sameWarren reports whether warren has the same address in the two
// connections, and the same labels at each time, as far as it knows them.
func (c canaryConnection) sameWarren(o canaryConnection) bool {
	same := func(reads ...knownLabels) bool {
		return !slices.ContainsFunc(reads, func(k knownLabels) bool { return !maps.Equal(k.set, reads[0].set) })
	}
	return c.source == o.source && same(slices.Concat(c.namespace, o.namespace)...) && same(slices.Concat(c.pod, o.pod)...)
}

// permittedBy reports whether a network policy can permit the connection. The
// policy types do not count: some network plugins apply an ingress rule also
// without the type Ingress.
func (c canaryConnection) permittedBy(np *networkingv1.NetworkPolicy) bool {
	return canMatch(&np.Spec.PodSelector, c.testPod) && slices.ContainsFunc(np.Spec.Ingress, func(rule networkingv1.NetworkPolicyIngressRule) bool {
		return portsInclude(rule.Ports, c.port) && c.comesFrom(rule.From)
	})
}

// comesFrom reports whether the peers of a rule can include warren. A rule
// with no peer permits each source.
func (c canaryConnection) comesFrom(peers []networkingv1.NetworkPolicyPeer) bool {
	return len(peers) == 0 || slices.ContainsFunc(peers, func(peer networkingv1.NetworkPolicyPeer) bool {
		switch {
		case peer.IPBlock != nil:
			return c.comesFromBlock(peer.IPBlock)
		case peer.NamespaceSelector == nil:
			// The peer has only pods of the sandbox namespace, and warren is
			// never in that namespace: refer to validate.
			return false
		case c.network.WarrenNamespace == "":
			// Warren is not a pod of the cluster.
			return false
		}
		return canMatch(peer.NamespaceSelector, c.namespace) && (peer.PodSelector == nil || canMatch(peer.PodSelector, c.pod))
	})
}

// comesFromBlock reports whether a network of a rule can include warren: the
// address from which warren connects, or an address of IngressCIDRs. A
// gateway can change the address of warren to an address of IngressCIDRs.
func (c canaryConnection) comesFromBlock(block *networkingv1.IPBlock) bool {
	network, ok := readNetwork(block.CIDR)
	if !ok || !c.source.IsValid() {
		return true
	}
	// excluded reports whether one exception has all addresses of a source.
	excluded := func(source netip.Prefix) bool {
		return slices.ContainsFunc(block.Except, func(cidr string) bool {
			except, ok := readNetwork(cidr)
			return ok && except.Bits() <= source.Bits() && except.Contains(source.Addr())
		})
	}
	sources := []netip.Prefix{netip.PrefixFrom(c.source, c.source.BitLen())}
	for _, cidr := range c.network.IngressCIDRs {
		if source, ok := readNetwork(cidr); ok {
			sources = append(sources, source)
		}
	}
	return slices.ContainsFunc(sources, func(source netip.Prefix) bool {
		return network.Overlaps(source) && !excluded(source)
	})
}

// portsInclude reports whether the ports of a rule can include a TCP port. A
// rule with no port permits all ports. A port with no protocol is a TCP port.
//
// The test pod has no port with a name, but the name of a TCP port counts.
// Some network plugins open the number that the name has in a different pod of
// the policy, or all TCP ports.
func portsInclude(ports []networkingv1.NetworkPolicyPort, port int32) bool {
	return len(ports) == 0 || slices.ContainsFunc(ports, func(p networkingv1.NetworkPolicyPort) bool {
		if p.Protocol != nil && *p.Protocol != corev1.ProtocolTCP {
			return false
		}
		if p.Port == nil || p.Port.Type == intstr.String {
			return true
		}
		first, last := p.Port.IntVal, p.Port.IntVal
		if p.EndPort != nil {
			last = *p.EndPort
		}
		return slices.ContainsFunc(append([]int32{port}, meshPorts...), func(n int32) bool { return first <= n && n <= last })
	})
}

// canMatch reports whether a selector can match the object at one of the times
// at which warren read its labels. A requirement on a label that warren does not
// know counts as a match. A selector that warren cannot read also counts.
func canMatch(selector *metav1.LabelSelector, reads []knownLabels) bool {
	s, err := metav1.LabelSelectorAsSelector(selector)
	if err != nil {
		return true
	}
	requirements, _ := s.Requirements()
	return slices.ContainsFunc(reads, func(k knownLabels) bool {
		return !slices.ContainsFunc(requirements, func(r k8slabels.Requirement) bool {
			if slices.ContainsFunc(pluginLabels, func(prefix string) bool { return strings.HasPrefix(r.Key(), prefix) }) {
				return false
			}
			_, known := k.set[r.Key()]
			return (known || k.all) && !r.Matches(k8slabels.Set(k.set))
		})
	})
}

// readNetwork reads a network of a rule. It returns false for a network whose
// addresses warren cannot compare. Kubernetes accepts some of them, for
// example 10.0.0.0/08 and the IPv6 form of an IPv4 network.
func readNetwork(cidr string) (netip.Prefix, bool) {
	prefix, err := netip.ParsePrefix(cidr)
	return prefix, err == nil && !prefix.Addr().Is4In6()
}

// sourceAddress returns the address from which warren connects to an address
// of the form host:port: the local address of a UDP socket that is connected
// to it. That operation sends no packet. If the system gives no such address,
// the result is not valid.
func sourceAddress(address string) netip.Addr {
	conn, err := net.Dial("udp", address)
	if err != nil {
		return netip.Addr{}
	}
	defer conn.Close()
	local, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return netip.Addr{}
	}
	return local.AddrPort().Addr().Unmap().WithZone("")
}

// maybePermittedError marks a test with no result because a network policy
// possibly permitted the successful connections of step 2. The next test
// comes earlier than after a different problem: refer to examineEnforcement.
type maybePermittedError struct {
	error
	// refusedBefore is true when an earlier test with the proof had the same
	// policies. The network plugin possibly stopped after that test.
	refusedBefore bool
}

func (e maybePermittedError) Unwrap() error { return e.error }

// permitSearch finds the network policies that possibly permitted the
// connections of step 2 of one test.
//
// Warren reads the policies and the labels before step 2 deletes the policy of
// the test pod, and again after the last connection. A network plugin applies a
// change some seconds later, and it does not always apply the changes in
// sequence. It can thus use a policy of one time with the labels of the other
// time. Warren compares each policy with each label that it read.
type permitSearch struct {
	m *Manager
	// own is the UID of the policy of the test pod.
	own types.UID
	// policies has the policies of the two times, and conn has the labels. A
	// policy that is there at the two times comes two times.
	policies []networkingv1.NetworkPolicy
	conn     canaryConnection
	// unknown has the cause of each read of the labels of warren that failed.
	unknown []string
	// beforeErr is the error of the list request before the delete. Warren then
	// knows only the policies and the labels of the second time.
	beforeErr error
}

// searchPermits starts the search for a test, before step 2 deletes the
// policy of the test pod.
func (m *Manager) searchPermits(ctx context.Context, address string, pod *corev1.Pod, own types.UID) *permitSearch {
	s := &permitSearch{m: m, own: own, conn: canaryConnection{
		network: m.cfg.Network, source: m.canarySource(address), port: int32(m.cfg.Port),
	}}
	s.beforeErr = s.read(ctx, pod)
	// The policy of the test pod always permits warren at this time.
	s.policies = slices.DeleteFunc(s.policies, func(np networkingv1.NetworkPolicy) bool { return np.UID == own })
	return s
}

// read adds the network policies and the labels of this time. pod is the test
// pod at this time: an admission webhook can add a label.
//
// If warren cannot read its namespace, it knows only the name of it. If warren
// cannot read its pod, it knows only the labels of the configuration.
func (s *permitSearch) read(ctx context.Context, pod *corev1.Pod) error {
	network, client := s.m.cfg.Network, s.m.cfg.Client
	list, err := client.NetworkingV1().NetworkPolicies(s.m.cfg.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list the network policies in the middle of the test: %w", err)
	}
	s.policies = append(s.policies, list.Items...)
	s.conn.testPod = append(s.conn.testPod, knownLabels{set: pod.Labels, all: true})
	if network.WarrenNamespace == "" {
		// Warren is not a pod of the cluster.
		return nil
	}
	failed := func(cause string) {
		if !slices.Contains(s.unknown, cause) {
			s.unknown = append(s.unknown, cause)
		}
	}
	ofNamespace := knownLabels{set: map[string]string{corev1.LabelMetadataName: network.WarrenNamespace}}
	if namespace, err := client.CoreV1().Namespaces().Get(ctx, network.WarrenNamespace, metav1.GetOptions{}); err != nil {
		failed("read the namespace of warren: " + err.Error())
	} else {
		ofNamespace = knownLabels{set: namespace.Labels, all: true}
	}
	ofPod := knownLabels{set: network.WarrenPodLabels}
	if network.WarrenPodName == "" {
		failed("the configuration does not have the name of the pod of warren")
	} else if own, err := client.CoreV1().Pods(network.WarrenNamespace).Get(ctx, network.WarrenPodName, metav1.GetOptions{}); err != nil {
		failed("read the pod of warren: " + err.Error())
	} else {
		ofPod = knownLabels{set: own.Labels, all: true}
	}
	s.conn.namespace = append(s.conn.namespace, ofNamespace)
	s.conn.pod = append(s.conn.pod, ofPod)
	return nil
}

// found returns the policies that can permit warren.
func (s *permitSearch) found() []networkingv1.NetworkPolicy {
	return slices.DeleteFunc(slices.Clone(s.policies), func(np networkingv1.NetworkPolicy) bool { return !s.conn.permittedBy(&np) })
}

// result returns the result of a test whose connections are successful
// without the policy of the test pod: errNotEnforced, or a
// maybePermittedError if a network policy possibly permitted them.
func (s *permitSearch) result(ctx context.Context, pod *corev1.Pod) error {
	if err := s.read(ctx, pod); err != nil {
		return maybePermittedError{error: err}
	}
	policies := s.found()
	for i := range policies {
		if np := &policies[i]; np.UID == s.own {
			return maybePermittedError{error: fmt.Errorf("the network policy %s of the test pod still exists after its delete request, because it has finalizers (%s). "+
				"It permits warren, thus the test has no result. Examine the program that must remove the finalizers", np.Name, nameList(np.Finalizers))}
		}
	}
	const (
		found = "the sandbox namespace %s has network policies that can permit warren to connect to the test pod (%s), thus the test has no result. "
		item  = "add the item {key: " + LabelCanary + ", operator: DoesNotExist} to the matchExpressions of the podSelector. "
	)
	causes := "Refer to docs/isolation.md, section 4.5, for the other causes"
	different := "a policy that the network plugin applied only after that test"
	if len(s.unknown) > 0 {
		causes += ". Warren does not know all its labels, thus these names can include a policy that does not permit warren: " + strings.Join(s.unknown, ", ")
		different = "a new label that warren cannot read"
	}
	// names has each policy. usual is true if one of them was not in the last
	// test with the proof.
	var names []string
	usual := false
	for _, np := range policies {
		names = append(names, np.Name)
		usual = usual || !s.refusedBefore(&np)
	}
	switch {
	case usual:
		return maybePermittedError{error: fmt.Errorf(found+"Each of them must not select the test pod, or must not permit warren. "+
			"To exclude the test pod, "+item+"If these policies do not permit warren, the cluster possibly does not apply network policies. "+causes,
			s.m.cfg.Namespace, nameList(names))}
	case s.beforeErr != nil:
		// A policy that is gone now possibly permitted the connections.
		return maybePermittedError{error: s.beforeErr}
	case len(names) > 0:
		return maybePermittedError{refusedBefore: true, error: fmt.Errorf(found+"An earlier test with the proof had the same policies, and the cluster refused warren. "+
			"Thus examine the network plugin first: the cluster possibly does not apply network policies. "+
			"A different cause is, for example, "+different+". "+
			"To get a result, exclude the test pod from these policies: "+item+causes, s.m.cfg.Namespace, nameList(names))}
	}
	return errNotEnforced
}

// proofPolicies has the network policies of the last test with the proof that
// warren could not exclude, although the cluster refused warren in that test.
type proofPolicies struct {
	// conn has the address and the labels of warren in that test.
	conn canaryConnection
	// generations has the generation of each policy, by UID. The API server
	// gives a policy a new generation with each change of its rules.
	generations map[types.UID]int64
}

// refusedBefore reports whether the last test with the proof had the same
// policy with the same rules, and warren had the same address and the same
// labels in that test.
func (s *permitSearch) refusedBefore(np *networkingv1.NetworkPolicy) bool {
	s.m.classMu.Lock()
	defer s.m.classMu.Unlock()
	generation, ok := s.m.proof.generations[np.UID]
	return ok && generation == np.Generation && s.m.proof.conn.sameWarren(s.conn)
}

// keepPolicies records the policies of a test with the proof that warren could
// not exclude. If their list request failed, the record of the previous proof
// stays. The record is for all runtime classes: what a policy permits does not
// depend on the class.
//
// When the connections of a later test are successful with the same policies,
// the network plugin possibly stopped. The record gives that test a different
// text and a higher log level. But the test has no result, because the record
// does not prove that the policies do not permit warren now:
//
//   - If warren cannot read its namespace or its pod, that object can have a new
//     label that warren does not know. A policy for this label then permits
//     warren.
//   - A network plugin does not always apply the changes in sequence. It can
//     apply a new policy some time after the delete of the policy of the test
//     pod, and thus after the test.
//
// A policy that permits warren must not stop the sandboxes of a correct
// cluster (docs/specs/07-kata-microvm.md, section 5.2.9).
func (s *permitSearch) keepPolicies() {
	if s.beforeErr != nil {
		return
	}
	generations := map[types.UID]int64{}
	for _, np := range s.found() {
		generations[np.UID] = np.Generation
	}
	s.m.classMu.Lock()
	defer s.m.classMu.Unlock()
	s.m.proof = proofPolicies{conn: s.conn, generations: generations}
}

// nameList returns the names in sorted order with commas between them. It has
// each name one time, and a maximum of 5 names.
func nameList(names []string) string {
	names = slices.Compact(slices.Sorted(slices.Values(names)))
	if len(names) > 5 {
		names = append(names[:5], "...")
	}
	return strings.Join(names, ", ")
}

package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"reflect"
	"slices"
	"sort"
	"strings"

	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"

	"github.com/coderpunch/warren/internal/policy"
)

// NetworkConfig has the data that warren needs to make the network policies
// of the sandboxes.
type NetworkConfig struct {
	// WarrenNamespace and WarrenPodLabels identify the pods of warren. Only
	// these pods can connect to a sandbox.
	WarrenNamespace string
	WarrenPodLabels map[string]string
	// WarrenPodName is the name of the pod of this process. It is empty if
	// warren is not a pod.
	WarrenPodName string
	// IngressCIDRs has more sources that can connect to a sandbox. Use it
	// when warren is not a pod of the cluster.
	IngressCIDRs []string
	// DNSNamespace and DNSPodLabels identify the DNS pods of the cluster.
	DNSNamespace string
	DNSPodLabels map[string]string
	// DNSCIDRs has more DNS servers, for example a DNS cache on each node.
	DNSCIDRs []string
	// DNSPorts has the ports of the DNS pods. The default is 53. Most
	// network plugins examine a connection after the change of the service
	// address to the pod address, thus the port of the pod is the correct
	// one (for example 5353 on OpenShift).
	DNSPorts []int32
	// AcceptedPolicies has the names of network policies in the sandbox
	// namespace that warren did not make, and that the administrator
	// accepts. A different policy with a rule stops the start of sandboxes.
	AcceptedPolicies []string
	// AllowOtherPods lets warren make the policy that refuses all
	// connections in a namespace that has pods of a different owner.
	AllowOtherPods bool
	// SkipEnforcementCheck turns off the test that shows whether the
	// cluster applies network policies.
	SkipEnforcementCheck bool

	// blocked has the networks of Blocked. validate makes it.
	blocked []netip.Prefix
	// BlockedCIDRs has more networks that the "internet" mode must not
	// permit, for example the public addresses of the nodes.
	BlockedCIDRs []string
}

// blockedIPv4 and blockedIPv6 are the networks that the "internet" mode does
// not permit: private networks, addresses of the same host or link (the
// metadata service of a cloud is one of them), and special networks.
var (
	blockedIPv4 = []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
		"192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4",
		// The platform service of Azure. Each node of Azure can connect to
		// it, and it has a public address.
		"168.63.129.16/32",
	}
	blockedIPv6 = []string{
		"::/128", "::1/128",
		// The local NAT64 network and 6to4. Their addresses contain IPv4
		// addresses. Kubernetes does not accept the network ::ffff:0:0/96 in
		// a policy: such an address is never in a packet on the network.
		"64:ff9b:1::/48", "2002::/16",
		"fc00::/7", "fe80::/10", "ff00::/8",
	}
)

// nat64 returns the IPv6 network that a NAT64 gateway changes into the given
// IPv4 network. A sandbox must not get to a private IPv4 network through
// such a gateway. The public IPv4 addresses stay possible.
func nat64(cidr string) (string, bool) {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil || !prefix.Addr().Is4() {
		return "", false
	}
	v4 := prefix.Addr().As4()
	addr := netip.AddrFrom16([16]byte{0x00, 0x64, 0xff, 0x9b, 0, 0, 0, 0, 0, 0, 0, 0, v4[0], v4[1], v4[2], v4[3]})
	return netip.PrefixFrom(addr, 96+prefix.Bits()).String(), true
}

// blockedNetworks returns the networks that the "internet" mode does not
// permit, for IPv4 and for IPv6. extra has more networks: the networks of
// the configuration and the addresses of the nodes that warren found.
func blockedNetworks(extra []string) (v4, v6 []string) {
	seen := map[string]bool{}
	add := func(cidr string) {
		if seen[cidr] {
			return
		}
		seen[cidr] = true
		if isIPv6(cidr) {
			v6 = append(v6, cidr)
			return
		}
		v4 = append(v4, cidr)
		if mapped, ok := nat64(cidr); ok && !seen[mapped] {
			seen[mapped] = true
			v6 = append(v6, mapped)
		}
	}
	for _, cidr := range blockedIPv4 {
		add(cidr)
	}
	for _, cidr := range blockedIPv6 {
		add(cidr)
	}
	for _, cidr := range extra {
		add(cidr)
	}
	sort.Strings(v4)
	sort.Strings(v6)
	return v4, v6
}

// Blocked reports whether the "internet" mode refuses a connection to an
// address, with the networks of the configuration.
func (c NetworkConfig) Blocked(addr netip.Addr) bool {
	list := c.blocked
	if list == nil {
		list = c.blockedPrefixes()
	}
	for _, prefix := range list {
		if prefix.Contains(addr.Unmap()) {
			return true
		}
	}
	return false
}

func (c NetworkConfig) blockedPrefixes() []netip.Prefix {
	v4, v6 := blockedNetworks(c.BlockedCIDRs)
	var out []netip.Prefix
	for _, cidr := range append(v4, v6...) {
		if prefix, err := netip.ParsePrefix(cidr); err == nil {
			out = append(out, prefix)
		}
	}
	return out
}

// validate examines the configuration and gives the defaults.
func (c *NetworkConfig) validate(sandboxNamespace string) error {
	if c.WarrenNamespace == "" && len(c.IngressCIDRs) == 0 {
		return errors.New("kube: the namespace of warren or an ingress network is necessary, if not no request can get to a sandbox")
	}
	if c.WarrenNamespace != "" && len(c.WarrenPodLabels) == 0 {
		return errors.New("kube: the pod labels of warren are necessary")
	}
	// The sandbox namespace has a policy that refuses all connections of
	// all its pods. Warren must not be one of them, and a sandbox must not
	// be in the namespace that has the connection key.
	if c.WarrenNamespace == sandboxNamespace {
		return fmt.Errorf("kube: the sandbox namespace %q is the namespace of warren. The sandboxes must have their own namespace", sandboxNamespace)
	}
	if c.DNSNamespace == "" {
		c.DNSNamespace = "kube-system"
	}
	if len(c.DNSPodLabels) == 0 {
		c.DNSPodLabels = map[string]string{"k8s-app": "kube-dns"}
	}
	if len(c.DNSPorts) == 0 {
		c.DNSPorts = []int32{53}
	}
	for _, port := range c.DNSPorts {
		if port < 1 || port > 65535 {
			return fmt.Errorf("kube: %d is not a DNS port", port)
		}
	}
	c.blocked = c.blockedPrefixes()
	// Kubernetes refuses a network policy that has a bad namespace or a bad
	// label. The policy of the test pod has no DNS rule, thus only the start
	// of the first sandbox would show a bad DNS value.
	for flag, namespace := range map[string]string{"--warren-namespace": c.WarrenNamespace, "--dns-namespace": c.DNSNamespace} {
		if namespace != "" && len(validation.IsDNS1123Label(namespace)) > 0 {
			return fmt.Errorf("kube: %s: %q is not the name of a namespace", flag, namespace)
		}
	}
	// An empty selector selects all pods. A rule must never have one.
	for flag, labels := range map[string]map[string]string{"--warren-pod-labels": c.WarrenPodLabels, "--dns-pod-labels": c.DNSPodLabels} {
		for key, value := range labels {
			if value == "" || len(validation.IsQualifiedName(key)) > 0 || len(validation.IsValidLabelValue(value)) > 0 {
				return fmt.Errorf("kube: %s: %q=%q is not a pod label. Use the form key=value with commas between the labels", flag, key, value)
			}
		}
	}
	for name, list := range map[string][]string{"ingress": c.IngressCIDRs, "DNS": c.DNSCIDRs, "blocked": c.BlockedCIDRs} {
		for _, cidr := range list {
			prefix, err := netip.ParsePrefix(cidr)
			// Kubernetes does not accept an IPv4 address in IPv6 form, and
			// an exception cannot be all addresses.
			if err != nil || prefix.Masked() != prefix || prefix.Addr().Is4In6() || prefix.Bits() == 0 {
				return fmt.Errorf("kube: the %s network %q is not a network, for example 10.20.0.0/16", name, cidr)
			}
		}
	}
	return nil
}

// isIPv6 reports whether a network that validate accepted is an IPv6 network.
func isIPv6(cidr string) bool {
	prefix, err := netip.ParsePrefix(cidr)
	return err == nil && prefix.Addr().Is6() && !prefix.Addr().Is4In6()
}

// buildDefaultDeny makes the policy that refuses all connections to and from
// all pods of the sandbox namespace. The policy of each sandbox then permits
// the connections of that sandbox. Without this policy, a pod that has no
// policy of its own could connect to all addresses.
func (m *Manager) buildDefaultDeny() *networkingv1.NetworkPolicy {
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      defaultDenyName,
			Namespace: m.cfg.Namespace,
			Labels:    map[string]string{LabelManagedBy: ManagedByValue},
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
		},
	}
}

// buildNetworkPolicy makes the policy of one start of a sandbox. The policy
// has the name of the Secret of that start, and it selects the pod of that
// start only.
//
// hostAddresses has the addresses of the nodes that warren found. A node can
// have a public address, and the kubelet and other services of the node
// listen on it. The "internet" mode must not permit them.
func (m *Manager) buildNetworkPolicy(start string, podLabels map[string]string, pol policy.Policy, hostAddresses []string) *networkingv1.NetworkPolicy {
	net := m.cfg.Network
	tcp, udp := corev1.ProtocolTCP, corev1.ProtocolUDP
	port := func(protocol *corev1.Protocol, n int32) networkingv1.NetworkPolicyPort {
		p := intstr.FromInt32(n)
		return networkingv1.NetworkPolicyPort{Protocol: protocol, Port: &p}
	}
	block := func(cidr string, except []string) networkingv1.NetworkPolicyPeer {
		return networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: cidr, Except: except}}
	}

	// Ingress: only warren, and only to the port of the server.
	var from []networkingv1.NetworkPolicyPeer
	if net.WarrenNamespace != "" {
		from = append(from, networkingv1.NetworkPolicyPeer{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{corev1.LabelMetadataName: net.WarrenNamespace}},
			PodSelector:       &metav1.LabelSelector{MatchLabels: net.WarrenPodLabels},
		})
	}
	for _, cidr := range net.IngressCIDRs {
		from = append(from, block(cidr, nil))
	}
	ingress := []networkingv1.NetworkPolicyIngressRule{{
		From:  from,
		Ports: []networkingv1.NetworkPolicyPort{port(&tcp, terminalPort)},
	}}

	egress := []networkingv1.NetworkPolicyEgressRule{}
	if pol.Network.AllowsDNS() {
		to := []networkingv1.NetworkPolicyPeer{{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{corev1.LabelMetadataName: net.DNSNamespace}},
			PodSelector:       &metav1.LabelSelector{MatchLabels: net.DNSPodLabels},
		}}
		for _, cidr := range net.DNSCIDRs {
			to = append(to, block(cidr, nil))
		}
		rule := networkingv1.NetworkPolicyEgressRule{To: to}
		for _, n := range net.DNSPorts {
			rule.Ports = append(rule.Ports, port(&udp, n), port(&tcp, n))
		}
		egress = append(egress, rule)
	}
	if pol.Network.Egress == policy.EgressInternet {
		v4, v6 := blockedNetworks(append(append([]string{}, net.BlockedCIDRs...), hostAddresses...))
		egress = append(egress, networkingv1.NetworkPolicyEgressRule{
			To: []networkingv1.NetworkPolicyPeer{block("0.0.0.0/0", v4), block("::/0", v6)},
		})
	}
	for _, d := range pol.Network.Allow {
		var peer networkingv1.NetworkPolicyPeer
		if d.CIDR != "" {
			peer = block(d.CIDR, nil)
		} else {
			// A destination in the cluster. An address of a pod can change,
			// and some network plugins do not compare a network with the
			// address of a pod.
			peer = networkingv1.NetworkPolicyPeer{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{corev1.LabelMetadataName: d.Namespace}},
				PodSelector:       &metav1.LabelSelector{MatchLabels: d.PodLabels},
			}
		}
		rule := networkingv1.NetworkPolicyEgressRule{To: []networkingv1.NetworkPolicyPeer{peer}}
		for _, n := range d.Ports {
			rule.Ports = append(rule.Ports, port(&tcp, n), port(&udp, n))
		}
		egress = append(egress, rule)
	}

	labels := map[string]string{LabelManagedBy: ManagedByValue}
	for _, key := range []string{LabelTemplate, LabelSource, LabelScope, LabelOwner, LabelSandbox} {
		if v, ok := podLabels[key]; ok {
			labels[key] = v
		}
	}
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name: start, Namespace: m.cfg.Namespace, Labels: labels,
			Annotations: map[string]string{AnnotationNetwork: networkRecord(pol.Network)},
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{LabelStart: start}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
			Ingress:     ingress,
			Egress:      egress,
		},
	}
}

// defaultDenyAttempts is the number of times that warren reads and repairs
// the policy of the namespace in one run, when a different writer changes
// the policy at the same time.
const defaultDenyAttempts = 3

// ensureDefaultDeny makes the policy that refuses all connections in the
// sandbox namespace, or repairs it. No sandbox starts before this function
// was successful one time, and no sandbox starts while warren knows that the
// policy is absent or wrong.
func (m *Manager) ensureDefaultDeny(ctx context.Context) error {
	policies := m.cfg.Client.NetworkingV1().NetworkPolicies(m.cfg.Namespace)
	want := m.buildDefaultDeny()
	// absent records that the namespace does not have the correct policy, and
	// that warren cannot make it.
	absent := func(err error) error {
		m.policyProblem.Store(err.Error())
		m.networkReady.Store(false)
		return err
	}
	// wrong is true after warren read a wrong policy in this run and
	// Kubernetes refused the repair with a conflict.
	wrong := false
	for attempt := 1; ; attempt++ {
		cur, err := policies.Get(ctx, defaultDenyName, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			// The policy stops all connections of all pods of the namespace.
			// Before warren makes it, make sure that the namespace has no pods
			// of a different owner.
			if err := m.otherPods(ctx); err != nil {
				return absent(err)
			}
			if _, err = policies.Create(ctx, want, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
				return absent(fmt.Errorf("make the network policy %s: %w", defaultDenyName, err))
			}
			m.cfg.Logger.Info("network policy made", "log", "audit", "policy", defaultDenyName)
		case err != nil:
			err = fmt.Errorf("read the network policy %s: %w", defaultDenyName, err)
			if wrong {
				// Warren read a wrong policy in this run, and it did not see
				// a correct policy after that.
				return absent(err)
			}
			// Warren does not know the state of the policy. One error of a read
			// request does not change the result of the previous run.
			if !m.networkReady.Load() {
				m.policyProblem.Store(err.Error())
			}
			return err
		case !apiequality.Semantic.DeepEqual(cur.Spec, want.Spec):
			// A person or a different program changed the policy. It could now
			// permit connections for all sandboxes.
			cur.Spec = want.Spec
			_, err = policies.Update(ctx, cur, metav1.UpdateOptions{})
			if apierrors.IsConflict(err) && attempt < defaultDenyAttempts {
				// A different writer changed the policy after the read. A
				// second warren process can do the same repair at the same
				// time, and the policy is then correct. Read it again.
				wrong = true
				continue
			}
			if err != nil {
				return absent(fmt.Errorf("repair the network policy %s: %w", defaultDenyName, err))
			}
			m.cfg.Logger.Warn("the network policy that refuses all connections was changed. Warren repaired it.",
				"log", "audit", "policy", defaultDenyName)
		}
		m.networkReady.Store(true)
		return nil
	}
}

// otherPods returns an error if the sandbox namespace has pods that warren
// did not make.
func (m *Manager) otherPods(ctx context.Context) error {
	if m.cfg.Network.AllowOtherPods {
		return nil
	}
	list, err := m.cfg.Client.CoreV1().Pods(m.cfg.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list the pods of the sandbox namespace: %w", err)
	}
	var names []string
	for _, pod := range list.Items {
		if pod.Labels[LabelManagedBy] != ManagedByValue && pod.Labels[LabelCanary] == "" {
			names = append(names, pod.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	return fmt.Errorf("the sandbox namespace %s has pods that warren did not make (%s). The network policy of warren would stop all their connections. "+
		"Give the sandboxes a namespace of their own", m.cfg.Namespace, nameList(names))
}

// reconcileNetworkPolicies makes sure that each pod has the network policy
// of the policy file of this moment. Thus a change of the network settings
// applies to the sandboxes that operate, and a policy that a person deleted
// comes back. It also deletes the network policies that have no pod. It adds
// its stops to the list of stops of the reaper run: the reaper sends their
// delete requests after the wait for the notice.
func (m *Manager) reconcileNetworkPolicies(ctx context.Context, pods []*corev1.Pod, live map[string]bool, stops *[]*podStop) {
	policies := m.cfg.Client.NetworkingV1().NetworkPolicies(m.cfg.Namespace)
	// List all policies of the namespace, not only the policies of warren.
	list, err := policies.List(ctx, metav1.ListOptions{})
	if err != nil {
		// The record of the node addresses in the policies stays as it is.
		m.cfg.Logger.Warn("cannot list the network policies", "error", err.Error())
		return
	}
	// Read the node addresses after the list of the policies, not before it.
	// Before the first lease of a pod, blockNode writes the policy of the
	// pod, and that write always changes the policy. The cache has the node
	// of the pod before that write. Thus one of these conditions is true:
	//   - The list has the policy from after that write. The addresses below
	//     then have the address of that node, and this run does not remove it.
	//   - The list has the policy from before that write. The update request
	//     of this run then has an old resource version, and Kubernetes
	//     refuses it.
	//
	// This run removes from the policies each address that is not in the
	// addresses below. Remove such an address from the record now, before
	// the writes, and not after them. If not, a pod that gets that node in
	// the time of the writes, or after a run that could not write all
	// policies, asks for no run: the record still has the address, and the
	// policies do not. The lock makes the read and the change one step for
	// nodeChanged. A pod event then comes before the read, and the addresses
	// have its node, or its handler sees the smaller record.
	m.mu.Lock()
	hosts := m.hostAddresses()
	kept := make(map[string]bool, len(hosts))
	for _, cidr := range hosts {
		if m.hosts[cidr] {
			kept[cidr] = true
		}
	}
	m.hosts = kept
	m.mu.Unlock()
	// complete is true while no write of a policy failed in this run.
	complete := true
	have := map[string]*networkingv1.NetworkPolicy{}
	var others []string
	for i := range list.Items {
		np := &list.Items[i]
		if np.Labels[LabelManagedBy] == ManagedByValue {
			have[np.Name] = np
			continue
		}
		// A network policy can only permit connections. A policy with no
		// rule permits nothing, thus it changes nothing.
		if len(np.Spec.Ingress) == 0 && len(np.Spec.Egress) == 0 {
			continue
		}
		if !slices.Contains(m.cfg.Network.AcceptedPolicies, np.Name) {
			others = append(others, np.Name)
		}
	}
	// A policy of a different owner can permit what the policies of warren
	// refuse, for example connections between all pods of the namespace.
	sort.Strings(others)
	m.otherPolicies.Store(int32(len(others)))
	if len(others) > 0 {
		m.cfg.Logger.Error("the sandbox namespace has network policies that warren did not make. They can permit connections that warren refuses. "+
			"No new sandbox starts until they are gone, or until the configuration of warren accepts them (--accepted-network-policies). "+
			"An accepted policy must not permit warren to connect to the test pod of the network policies (docs/isolation.md, section 3.6).", "policies", others)
	}

	for _, pod := range pods {
		start := pod.Labels[LabelStart]
		if start == "" || pod.DeletionTimestamp != nil {
			continue
		}
		cur := have[start]
		pol, status := m.podPolicy(pod.Labels)
		switch status {
		case policy.StatusUsable, policy.StatusBlocked:
			if string(pol.Scope) != pod.Labels[LabelScope] {
				// The pod has no policy at this time. Its network policy
				// stays as it is until the reaper stops the pod.
				continue
			}
		case policy.StatusHeld:
			// Warren cannot read the template, and the pod continues
			// (docs/specs/06-writable-templates.md, section 7.3). Keep the
			// recorded settings, with the node addresses of this run: the
			// policy adds no permission and removes none. With no network
			// policy, or with a record that warren cannot read, change
			// nothing: the policy of the namespace refuses all connections
			// of a pod with no policy.
			if cur == nil {
				continue
			}
			network, ok := recordedNetwork(cur.Annotations[AnnotationNetwork])
			if !ok {
				continue
			}
			pol = policy.Policy{}
			pol.Network = network
		default:
			// A template in deletion, or no policy: the network policy
			// stays as it is, and the reaper stops the pod.
			continue
		}
		want := m.buildNetworkPolicy(start, pod.Labels, pol, hosts)
		want.OwnerReferences = []metav1.OwnerReference{podOwner(pod)}
		switch {
		case cur == nil:
			if _, err := policies.Create(ctx, want, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
				m.cfg.Logger.Warn("cannot make the network policy of a sandbox", "sandbox", pod.Name, "error", err.Error())
				complete = false
				continue
			}
			m.cfg.Logger.Warn("a sandbox had no network policy. Warren made it again.", "log", "audit", "sandbox", pod.Name, "policy", start)
		case !apiequality.Semantic.DeepEqual(cur.Spec, want.Spec) || cur.Annotations[AnnotationNetwork] != want.Annotations[AnnotationNetwork] ||
			len(cur.OwnerReferences) == 0:
			// Did the administrator remove a permission? A network plugin
			// can let an open connection continue after a change of the
			// policy. Only a stop of the pod closes such a connection.
			removed := narrower(cur.Annotations[AnnotationNetwork], pol.Network)
			// After a removed permission, the record of the previous
			// settings stays: the policy goes away with its pod. If the
			// stop of the pod fails, the next run finds the removed
			// permission again, and it tries the stop again. The policy
			// itself needs no second change then.
			if !removed || !apiequality.Semantic.DeepEqual(cur.Spec, want.Spec) || len(cur.OwnerReferences) == 0 {
				cur.Spec = want.Spec
				// With the pod as owner, Kubernetes deletes the policy with
				// the pod.
				cur.OwnerReferences = want.OwnerReferences
				if cur.Annotations == nil {
					cur.Annotations = map[string]string{}
				}
				if !removed {
					cur.Annotations[AnnotationNetwork] = want.Annotations[AnnotationNetwork]
				}
				if _, err := policies.Update(ctx, cur, metav1.UpdateOptions{}); err != nil {
					m.cfg.Logger.Warn("cannot change the network policy of a sandbox", "sandbox", pod.Name, "error", err.Error())
					complete = false
					// The stop does not need the change: the next pod gets
					// a new network policy.
					if !removed {
						continue
					}
				} else {
					m.cfg.Logger.Info("network policy of a sandbox changed", "log", "audit", "sandbox", pod.Name, "policy", start,
						"template", pod.Labels[LabelTemplate], "restart", removed)
				}
			}
			if removed {
				if s := m.beginStop(ctx, pod, "network_changed", false); s != nil {
					*stops = append(*stops, s)
				}
			}
		}
	}
	// Record a new node address only when this run put it into the
	// policies. From here, a pod event asks for a run of the reaper only for
	// a node address that this run did not have. After a run that could not
	// write a policy, the record has no new address. The next event of a pod
	// on a new node then asks for a run again.
	if complete {
		known := make(map[string]bool, len(hosts))
		for _, cidr := range hosts {
			known[cidr] = true
		}
		m.mu.Lock()
		m.hosts = known
		m.mu.Unlock()
	}

	now := m.now()
	for name, np := range have {
		if name == defaultDenyName || live[name] || now.Sub(np.CreationTimestamp.Time) < orphanAge {
			continue
		}
		// The test of the network plugin, of this process or of a second
		// process, makes its policy before its pod, and the pod is not in
		// the cache. Without its policy, the test gives a wrong result.
		if strings.HasPrefix(name, canaryPrefix) && now.Sub(np.CreationTimestamp.Time) < canaryMaxTime {
			continue
		}
		// A start request makes the network policy before the pod.
		m.mu.Lock()
		st := m.sandboxes[np.Labels[LabelSandbox]]
		starting := st != nil && (st.starting || st.creating)
		m.mu.Unlock()
		if starting || m.podUses(ctx, np.Labels[LabelSandbox], name) {
			continue
		}
		if err := policies.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &np.UID}}); err == nil {
			m.cfg.Logger.Info("deleted a network policy that had no sandbox", "policy", name)
		}
	}
}

// networkRecord is the form of the network settings in the annotation of a
// network policy.
type networkRecordData struct {
	Internet bool                 `json:"internet"`
	DNS      bool                 `json:"dns"`
	Allow    []policy.Destination `json:"allow,omitempty"`
}

func networkRecord(n policy.Network) string {
	data, _ := json.Marshal(networkRecordData{Internet: n.Egress == policy.EgressInternet, DNS: n.AllowsDNS(), Allow: n.Allow})
	return string(data)
}

// recordedNetwork reads the network settings of a record, the annotation of
// a network policy (refer to networkRecord). It reports false for a record
// that warren cannot read.
func recordedNetwork(record string) (policy.Network, bool) {
	var data networkRecordData
	if err := json.Unmarshal([]byte(record), &data); err != nil {
		return policy.Network{}, false
	}
	n := policy.Network{Egress: policy.EgressNone, DNS: &data.DNS, Allow: data.Allow}
	if data.Internet {
		n.Egress = policy.EgressInternet
	}
	return n, true
}

// narrower reports whether new network settings remove a permission of the
// settings in a record. A record that warren cannot read gives false: the
// settings did not come from a policy file.
func narrower(record string, now policy.Network) bool {
	var old networkRecordData
	if err := json.Unmarshal([]byte(record), &old); err != nil {
		return false
	}
	if (old.Internet && now.Egress != policy.EgressInternet) || (old.DNS && !now.AllowsDNS()) {
		return true
	}
	for _, d := range old.Allow {
		found := false
		for _, n := range now.Allow {
			if reflect.DeepEqual(d, n) {
				found = true
			}
		}
		if !found {
			return true
		}
	}
	return false
}

// hostAddresses returns the addresses of the nodes that have a sandbox pod,
// each as a network of one address.
func (m *Manager) hostAddresses() []string {
	seen := map[string]bool{}
	for _, obj := range m.informer.GetStore().List() {
		for _, cidr := range m.podHosts(obj.(*corev1.Pod)) {
			seen[cidr] = true
		}
	}
	out := make([]string, 0, len(seen))
	for cidr := range seen {
		out = append(out, cidr)
	}
	sort.Strings(out)
	return out
}

// policyHosts returns the node addresses for a policy that warren makes or
// changes between two runs of the reaper: the addresses of the cache, the
// addresses of the record, and the addresses that the caller gives. The
// record can have the address of a node that has no sandbox at this time. A
// pod that gets that node later asks for no run of the reaper, because the
// record has the address. Thus each policy must have each address of the
// record.
func (m *Manager) policyHosts(more ...string) []string {
	hosts := m.hostAddresses()
	m.mu.Lock()
	for cidr := range m.hosts {
		if !slices.Contains(hosts, cidr) {
			hosts = append(hosts, cidr)
		}
	}
	m.mu.Unlock()
	for _, cidr := range more {
		if !slices.Contains(hosts, cidr) {
			hosts = append(hosts, cidr)
		}
	}
	sort.Strings(hosts)
	return hosts
}

// blockNode makes sure, before the first lease of a pod, that the network
// policy of the pod does not permit a public address of the node of the pod.
// The start request makes the policy before Kubernetes selects the node, and
// the reaper corrects the policy only at its next run. No program of a user
// runs in a sandbox before its first lease.
func (m *Manager) blockNode(ctx context.Context, pod *corev1.Pod) error {
	m.mu.Lock()
	done := m.stateLocked(pod.Name).nodeBlocked == pod.UID
	m.mu.Unlock()
	if done {
		return nil
	}
	start := pod.Labels[LabelStart]
	// The address of this pod comes from the pod, not from the cache: the
	// cache can be older. The addresses of the record are necessary also for
	// a pod on a node with no public address: a run of the reaper can record
	// a new node address after the start request made this policy, and
	// before the pod of this sandbox was in the pods of that run.
	own := m.podHosts(pod)
	hosts := m.policyHosts(own...)
	pol, status := m.podPolicy(pod.Labels)
	usable := status == policy.StatusUsable || status == policy.StatusBlocked
	if usable && len(hosts) > 0 && start != "" && pol.Network.Egress == policy.EgressInternet {
		policies := m.cfg.Client.NetworkingV1().NetworkPolicies(m.cfg.Namespace)
		cur, err := policies.Get(ctx, start, metav1.GetOptions{})
		if err != nil {
			// If the policy is absent, the reaper makes it again.
			return err
		}
		// Read the node addresses again, after the read of the policy. A run
		// of the reaper can write this policy with a new node address. If it
		// wrote before the read of the policy, the addresses of this moment
		// have that address. If it writes after that read, Kubernetes refuses
		// the update request below, and the caller tries again. With the
		// addresses from before the read of the policy, the update request
		// would remove the new address, and Kubernetes would accept it.
		hosts = m.policyHosts(own...)
		// Change the rules only. The record of the network settings stays,
		// thus the reaper still sees a permission that the policy file
		// removed.
		want := m.buildNetworkPolicy(start, pod.Labels, pol, hosts)
		// Write the policy also when its rules are correct already: the
		// annotation gets the UID of the pod. The policy can have the address
		// of the node from its start, because a different sandbox was on that
		// node. A run of the reaper can be in progress with node addresses
		// that do not have this node. Its update request has the resource
		// version from its list of the policies. This write gives the policy
		// a new resource version, thus Kubernetes refuses that request. An
		// update request with no change would not give a new version.
		// A pod on a node with no public address needs that write only when
		// the rules are not correct.
		if !apiequality.Semantic.DeepEqual(cur.Spec.Egress, want.Spec.Egress) || (len(own) > 0 && cur.Annotations[AnnotationNodeBlocked] != string(pod.UID)) {
			cur.Spec.Egress = want.Spec.Egress
			if cur.Annotations == nil {
				cur.Annotations = map[string]string{}
			}
			cur.Annotations[AnnotationNodeBlocked] = string(pod.UID)
			if _, err := policies.Update(ctx, cur, metav1.UpdateOptions{}); err != nil {
				return err
			}
			m.cfg.Logger.Info("network policy of a sandbox changed: it has the addresses of the nodes now", "log", "audit",
				"sandbox", pod.Name, "policy", start)
		}
	}
	m.mu.Lock()
	m.stateLocked(pod.Name).nodeBlocked = pod.UID
	m.mu.Unlock()
	return nil
}

// podHosts returns the addresses of the node of a pod, each as a network of
// one address. An address in a network that the configuration refuses
// already is not in the result: if it was, each new node would change the
// network policies of all sandboxes.
func (m *Manager) podHosts(pod *corev1.Pod) []string {
	ips := []string{pod.Status.HostIP}
	for _, h := range pod.Status.HostIPs {
		ips = append(ips, h.IP)
	}
	var out []string
	for _, ip := range ips {
		if addr, err := netip.ParseAddr(ip); err == nil && !m.cfg.Network.Blocked(addr) {
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()).String())
		}
	}
	return out
}

// podOwner returns the owner reference for an object that must go away with
// a pod.
func podOwner(pod *corev1.Pod) metav1.OwnerReference {
	return metav1.OwnerReference{APIVersion: "v1", Kind: "Pod", Name: pod.Name, UID: pod.UID}
}

// SelfCheck examines the pod of warren itself, before warren starts a
// sandbox. A wrong configuration here has a bad result with no message: no
// request gets to a sandbox, or a sandbox can connect to the cluster.
//
// If warren is not a pod, or if warren cannot read its pod or its namespace,
// the function examines what it can.
func SelfCheck(ctx context.Context, client kubernetes.Interface, net NetworkConfig, serviceHost string, logger *slog.Logger) error {
	if addr, err := netip.ParseAddr(serviceHost); err == nil && !net.Blocked(addr) {
		return fmt.Errorf("the address %s of the Kubernetes API is not in a network that the internet mode refuses. "+
			"A sandbox could connect to the services of the cluster. %s", addr, blockedHint)
	}
	if net.WarrenNamespace == "" {
		return nil
	}
	if err := checkOwnPod(ctx, client, net, logger); err != nil {
		return err
	}
	if net.SkipEnforcementCheck {
		return nil
	}
	// The test of the network plugin reads the labels of the namespace: refer to
	// permit.go. This read is optional, thus it comes last. A Kubernetes API that
	// does not answer it must not use the time of the checks of the pod.
	if _, err := client.CoreV1().Namespaces().Get(ctx, net.WarrenNamespace, metav1.GetOptions{}); err != nil {
		logger.Warn("warren cannot read its own namespace, thus it does not know each label of that namespace. "+
			"In the test of the network plugin, a network policy of a different owner for a namespace label can then hide a network plugin that stopped (docs/isolation.md, section 4.5). "+
			"Give the service account of warren the permission of docs/isolation.md, section 9.", "namespace", net.WarrenNamespace, "error", err.Error())
	}
	return nil
}

const blockedHint = "Add the network to the blocked networks of the configuration (--egress-blocked-cidrs)."

// checkOwnPod examines the labels, the network, and the addresses of the pod of
// warren.
func checkOwnPod(ctx context.Context, client kubernetes.Interface, net NetworkConfig, logger *slog.Logger) error {
	if net.WarrenPodName == "" {
		return nil
	}
	pod, err := client.CoreV1().Pods(net.WarrenNamespace).Get(ctx, net.WarrenPodName, metav1.GetOptions{})
	if err != nil {
		logger.Warn("warren cannot read its own pod, thus it cannot examine its labels, its address, and its use of the node network. "+
			"In the test of the network plugin, a network policy of a different owner for a pod label can then hide a network plugin that stopped (docs/isolation.md, section 4.5). "+
			"Give the service account of warren the permission of docs/isolation.md, section 9. "+
			"Set the variable WARREN_POD_NAME from the field metadata.name: the host name is not the pod name for a pod with hostNetwork. "+
			"If no request gets to a sandbox, examine the pod labels in the configuration of warren.", "pod", net.WarrenPodName, "error", err.Error())
		return nil
	}
	for key, value := range net.WarrenPodLabels {
		if pod.Labels[key] != value {
			return fmt.Errorf("the pod of warren does not have the label %s=%s of the configuration (--warren-pod-labels). "+
				"The network policy of a sandbox would refuse warren", key, value)
		}
	}
	if pod.Spec.HostNetwork {
		return errors.New("the pod of warren uses the network of its node (hostNetwork). " +
			"A network policy cannot select such a pod, thus no request would get to a sandbox")
	}
	for _, ip := range pod.Status.PodIPs {
		if addr, err := netip.ParseAddr(ip.IP); err == nil && !net.Blocked(addr) {
			return fmt.Errorf("the pod address %s is not in a network that the internet mode refuses. "+
				"A sandbox could connect to the other pods of the cluster. %s", addr, blockedHint)
		}
	}
	return nil
}

// permission is the verbs of one resource.
type permission struct {
	group, resource string
	verbs           []string
}

// requiredPermissions are the operations that warren does in the sandbox
// namespace.
var requiredPermissions = []permission{
	{"", "pods", []string{"get", "list", "watch", "create", "delete", "patch"}},
	{"", "secrets", []string{"get", "list", "create", "delete", "patch"}},
	{"", "persistentvolumeclaims", []string{"get", "list", "watch", "create", "delete", "patch"}},
	{"networking.k8s.io", "networkpolicies", []string{"get", "list", "create", "update", "patch", "delete"}},
}

// templatePermission is the operations on the ConfigMaps of the user
// templates (docs/specs/06-writable-templates.md, section 7.1). Warren
// needs them only with the user templates on.
var templatePermission = permission{"", "configmaps", []string{"get", "list", "watch", "create", "update", "delete"}}

// permissions returns the operations that warren does in the sandbox
// namespace. templates is true with the user templates on.
func permissions(templates bool) []permission {
	if templates {
		return append(slices.Clone(requiredPermissions), templatePermission)
	}
	return requiredPermissions
}

// RequiredPermissions returns the operations of the sandbox namespace as the
// rules of a Role, one rule for each resource. templates is true with the
// user templates on: the rules then also have the ConfigMaps. The Helm chart
// gives the Role of warren these rules, and its render tests compare the two
// lists.
func RequiredPermissions(templates bool) []rbacv1.PolicyRule {
	list := permissions(templates)
	rules := make([]rbacv1.PolicyRule, 0, len(list))
	for _, p := range list {
		rules = append(rules, rbacv1.PolicyRule{
			APIGroups: []string{p.group},
			Resources: []string{p.resource},
			Verbs:     slices.Clone(p.verbs),
		})
	}
	return rules
}

// MissingPermissions asks Kubernetes which of the necessary permissions the
// service account of warren does not have in the sandbox namespace. With a
// permission that is absent, warren would fail later, and some failures have
// no message: for example, a change of the policy file would not get to the
// network policies. templates is true with the user templates on: warren
// then also needs the permission for the ConfigMaps.
func MissingPermissions(ctx context.Context, client kubernetes.Interface, namespace string, templates bool) ([]string, error) {
	var missing []string
	for _, p := range permissions(templates) {
		for _, verb := range p.verbs {
			review := &authorizationv1.SelfSubjectAccessReview{Spec: authorizationv1.SelfSubjectAccessReviewSpec{
				ResourceAttributes: &authorizationv1.ResourceAttributes{Namespace: namespace, Group: p.group, Resource: p.resource, Verb: verb},
			}}
			result, err := client.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, review, metav1.CreateOptions{})
			if err != nil {
				return nil, err
			}
			if !result.Status.Allowed {
				missing = append(missing, verb+" "+p.resource)
			}
		}
	}
	return missing, nil
}

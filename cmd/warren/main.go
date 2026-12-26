// Command warren is a Kubernetes orchestrator for Open Terminal sandboxes.
package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	// The binary has a copy of the time zone database for the reset
	// schedules of the policies. Go uses it only when the system has no
	// database (docs/specs/05-scheduled-reset.md, section 3.1).
	_ "time/tzdata"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/coderpunch/warren/internal/api"
	"github.com/coderpunch/warren/internal/auth"
	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/kube"
	"github.com/coderpunch/warren/internal/metrics"
	"github.com/coderpunch/warren/internal/openapi"
	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/proxy"
	"github.com/coderpunch/warren/internal/server"
	"github.com/coderpunch/warren/internal/template"
)

type config struct {
	listen         string
	adminListen    string
	apiKeyFile     string
	policyFile     string
	tlsCertFile    string
	tlsKeyFile     string
	devUpstreamURL string
	devUpstreamKey string
	logLevel       string
	allowSetCookie bool
	shutdownDelay  time.Duration

	kubeconfig       string
	sandboxNamespace string
	sandboxImage     string
	idleTimeout      time.Duration
	maxLifetime      time.Duration
	startTimeout     time.Duration
	maxPerUser       int
	maxSandboxes     int
	maxVolumes       int
	maxVolumesTotal  int
	volumeDelay      time.Duration

	warrenNamespace string
	podName         string
	warrenPodLabels string
	ingressCIDRs    string
	dnsNamespace    string
	dnsPodLabels    string
	dnsCIDRs        string
	blockedCIDRs    string
	dnsPorts        string
	acceptedNP      string
	allowOtherPods  bool
	skipNetworkTest bool
	openAPIFile     string
}

// version is the version of the build. The build sets it with
// -ldflags "-X main.version=<version>".
var version = "dev"

// errVersion is the result of parseFlags for the flag --version.
var errVersion = errors.New("version flag")

// printVersion writes the version of the build and one line feed.
func printVersion(w io.Writer) {
	fmt.Fprintln(w, version)
}

// resetDrainWait is the maximum wait for the scheduled resets after a stop
// signal: the 40 seconds of kube.Config.ResetVolumeWait and 5 seconds for
// the records. The test of the network plugin deletes its objects in the
// same time. The grace period of the warren pod includes this wait.
const resetDrainWait = 45 * time.Second

// recordWait is the maximum wait for the audit records of the requests that
// warren cut at its stop.
const recordWait = 2 * time.Second

// defaultImage is the image variant of Open Terminal that needs no root
// privilege (docs/open-terminal-api.md, section 8.5).
const defaultImage = "ghcr.io/open-webui/open-terminal:0.18.1-openshift"

func envDuration(name string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(name)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %q is not a duration", name, v)
	}
	return d, nil
}

// envBool returns true if an environment variable has a true value.
func envBool(name string) bool {
	b, _ := strconv.ParseBool(os.Getenv(name))
	return b
}

func envInt(name string, def int) (int, error) {
	v := os.Getenv(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %q is not a number", name, v)
	}
	return n, nil
}

// envDefault returns the value of an environment variable, or a default.
// An empty variable is the same as an absent variable.
func envDefault(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func parseFlags(args []string) (config, error) {
	var c config
	allowSetCookie := false
	if v := os.Getenv("WARREN_ALLOW_SET_COOKIE"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return c, fmt.Errorf("WARREN_ALLOW_SET_COOKIE: %q is not true or false", v)
		}
		allowSetCookie = b
	}
	idle, err := envDuration("WARREN_IDLE_TIMEOUT", 30*time.Minute)
	if err != nil {
		return c, err
	}
	maxLifetime, err := envDuration("WARREN_MAX_LIFETIME", 0)
	if err != nil {
		return c, err
	}
	startTimeout, err := envDuration("WARREN_START_TIMEOUT", 10*time.Minute)
	if err != nil {
		return c, err
	}
	maxPerUser, err := envInt("WARREN_MAX_SANDBOXES_PER_USER", 5)
	if err != nil {
		return c, err
	}
	maxSandboxes, err := envInt("WARREN_MAX_SANDBOXES", 0)
	if err != nil {
		return c, err
	}
	maxVolumes, err := envInt("WARREN_MAX_VOLUMES_PER_USER", 20)
	if err != nil {
		return c, err
	}
	maxVolumesTotal, err := envInt("WARREN_MAX_VOLUMES", 0)
	if err != nil {
		return c, err
	}
	volumeDelay, err := envDuration("WARREN_VOLUME_DELETE_DELAY", 10*time.Minute)
	if err != nil {
		return c, err
	}
	shutdownDelay, err := envDuration("WARREN_SHUTDOWN_DELAY", 5*time.Second)
	if err != nil {
		return c, err
	}
	fs := flag.NewFlagSet("warren", flag.ContinueOnError)
	fs.StringVar(&c.kubeconfig, "kubeconfig", envDefault("WARREN_KUBECONFIG", ""), "kubeconfig file (the default is the configuration of the pod)")
	fs.StringVar(&c.sandboxNamespace, "sandbox-namespace", envDefault("WARREN_SANDBOX_NAMESPACE", ""), "namespace for the sandbox pods")
	fs.StringVar(&c.sandboxImage, "sandbox-image", envDefault("WARREN_SANDBOX_IMAGE", defaultImage), "container image of a sandbox, for a policy that sets no image")
	fs.DurationVar(&c.idleTimeout, "idle-timeout", idle, "stop a sandbox after this time with no use, for a policy that sets no time (0 = never)")
	fs.DurationVar(&c.maxLifetime, "max-lifetime", maxLifetime, "stop a sandbox pod at this age, also during use, for a policy that sets no time (0 = never)")
	fs.DurationVar(&c.startTimeout, "start-timeout", startTimeout, "delete a sandbox that is not ready after this time")
	fs.IntVar(&c.maxPerUser, "max-sandboxes-per-user", maxPerUser, "maximum number of sandboxes that one user can start (0 = no limit)")
	fs.IntVar(&c.maxSandboxes, "max-sandboxes", maxSandboxes, "maximum number of sandboxes (0 = no limit)")
	fs.IntVar(&c.maxVolumes, "max-volumes-per-user", maxVolumes, "maximum number of volumes of the chat scope and the model scope, and of the user templates in each scope, that one user can have (0 = no limit)")
	fs.IntVar(&c.maxVolumesTotal, "max-volumes", maxVolumesTotal, "maximum number of volumes (0 = no limit)")
	fs.DurationVar(&c.volumeDelay, "volume-delete-delay", volumeDelay, "after a start of warren and after a change of the policy file, delete no volume and do no scheduled reset for this time")
	fs.StringVar(&c.warrenNamespace, "warren-namespace", envDefault("WARREN_NAMESPACE", ownNamespace()), "namespace of the warren pods (the default is the namespace of this pod)")
	fs.StringVar(&c.podName, "pod-name", envDefault("WARREN_POD_NAME", ""), "name of this pod, from the field metadata.name (the default is the host name, which is not the pod name for a pod with hostNetwork)")
	fs.StringVar(&c.warrenPodLabels, "warren-pod-labels", envDefault("WARREN_POD_LABELS", "app.kubernetes.io/name=warren"), "labels of the warren pods, as key=value with commas. Only these pods can connect to a sandbox.")
	fs.StringVar(&c.ingressCIDRs, "ingress-cidrs", envDefault("WARREN_INGRESS_CIDRS", ""), "more networks that can connect to a sandbox, with commas (for a warren that is not a pod)")
	fs.StringVar(&c.dnsNamespace, "dns-namespace", envDefault("WARREN_DNS_NAMESPACE", "kube-system"), "namespace of the DNS pods of the cluster")
	fs.StringVar(&c.dnsPodLabels, "dns-pod-labels", envDefault("WARREN_DNS_POD_LABELS", "k8s-app=kube-dns"), "labels of the DNS pods of the cluster, as key=value with commas")
	fs.StringVar(&c.dnsCIDRs, "dns-cidrs", envDefault("WARREN_DNS_CIDRS", ""), "more DNS servers that a sandbox can use, as networks with commas (for example a DNS cache on each node)")
	fs.StringVar(&c.dnsPorts, "dns-ports", envDefault("WARREN_DNS_PORTS", "53"), "ports of the DNS pods of the cluster, with commas (5353 on OpenShift)")
	fs.StringVar(&c.acceptedNP, "accepted-network-policies", envDefault("WARREN_ACCEPTED_NETWORK_POLICIES", ""), "names of network policies in the sandbox namespace that warren did not make and that you accept, with commas. A different policy stops the start of sandboxes.")
	fs.BoolVar(&c.allowOtherPods, "allow-other-pods", envBool("WARREN_ALLOW_OTHER_PODS"), "let warren stop all connections in a sandbox namespace that has pods of a different owner (not recommended)")
	fs.BoolVar(&c.skipNetworkTest, "skip-network-policy-test", envBool("WARREN_SKIP_NETWORK_POLICY_TEST"), "do not test if the cluster applies network policies (not recommended)")
	fs.StringVar(&c.blockedCIDRs, "egress-blocked-cidrs", envDefault("WARREN_EGRESS_BLOCKED_CIDRS", ""), "more networks that a sandbox with internet access must not get to, with commas (for example public addresses of the nodes)")
	fs.DurationVar(&c.shutdownDelay, "shutdown-delay", shutdownDelay, "after a stop signal, continue to serve for this time, until Kubernetes sends no more requests")
	fs.StringVar(&c.openAPIFile, "openapi-file", envDefault("WARREN_OPENAPI_FILE", ""), "OpenAPI document for the tool list (the default is the document of Open Terminal 0.18.1)")
	fs.StringVar(&c.listen, "listen", envDefault("WARREN_LISTEN", ":8080"), "address for Open WebUI traffic")
	fs.StringVar(&c.adminListen, "admin-listen", envDefault("WARREN_ADMIN_LISTEN", ":9090"), "address for health checks")
	fs.StringVar(&c.apiKeyFile, "api-key-file", envDefault("WARREN_API_KEY_FILE", ""), "file with the connection key (one key on each line)")
	fs.StringVar(&c.policyFile, "policy-file", envDefault("WARREN_POLICY_FILE", ""), "YAML file with the sandbox policies")
	fs.StringVar(&c.tlsCertFile, "tls-cert-file", envDefault("WARREN_TLS_CERT_FILE", ""), "TLS certificate file (optional)")
	fs.StringVar(&c.tlsKeyFile, "tls-key-file", envDefault("WARREN_TLS_KEY_FILE", ""), "TLS private key file (optional)")
	fs.StringVar(&c.devUpstreamURL, "dev-upstream-url", envDefault("WARREN_DEV_UPSTREAM_URL", ""), "DEVELOPMENT ONLY: send all sandboxes to this one Open Terminal server")
	fs.StringVar(&c.devUpstreamKey, "dev-upstream-key-file", envDefault("WARREN_DEV_UPSTREAM_KEY_FILE", ""), "DEVELOPMENT ONLY: file with the API key of that server")
	fs.StringVar(&c.logLevel, "log-level", envDefault("WARREN_LOG_LEVEL", "info"), "debug, info, warn, or error")
	fs.BoolVar(&c.allowSetCookie, "allow-set-cookie", allowSetCookie, "let an application in a sandbox set browser cookies (not recommended)")
	// The flag --version has no environment variable.
	showVersion := fs.Bool("version", false, "print the version and stop")
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	// The flag --version needs no other flag and no file.
	if *showVersion {
		return c, errVersion
	}
	// The flag package stops at the first argument that is not a flag and
	// ignores all subsequent flags. Refuse such a command line.
	if fs.NArg() > 0 {
		return c, fmt.Errorf("unexpected argument %q (write a boolean flag as --flag=false)", fs.Arg(0))
	}
	if c.apiKeyFile == "" {
		return c, errors.New("--api-key-file is necessary")
	}
	if c.policyFile == "" {
		return c, errors.New("--policy-file is necessary")
	}
	if (c.tlsCertFile == "") != (c.tlsKeyFile == "") {
		return c, errors.New("--tls-cert-file and --tls-key-file must be set together")
	}
	if c.devUpstreamURL == "" && c.sandboxNamespace == "" {
		return c, errors.New("--sandbox-namespace is necessary")
	}
	if c.idleTimeout < 0 || c.maxLifetime < 0 || c.startTimeout <= 0 || c.maxPerUser < 0 || c.maxSandboxes < 0 || c.maxVolumes < 0 || c.maxVolumesTotal < 0 || c.volumeDelay < 0 || c.shutdownDelay < 0 {
		return c, errors.New("a time or a limit has a negative value")
	}
	if c.maxLifetime > 0 && c.maxLifetime < policy.MinMaxLifetime {
		return c, fmt.Errorf("--max-lifetime must be 0 (no maximum lifetime) or a minimum of %s", policy.MinMaxLifetime)
	}
	return c, nil
}

func newLogger(level string) (*slog.Logger, error) {
	var l slog.Level
	if err := l.UnmarshalText([]byte(level)); err != nil {
		return nil, fmt.Errorf("log level: %w", err)
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: l})), nil
}

// kubeBackend makes the Kubernetes backend. With the user templates on (the
// source has template rules), it also makes the template cache and gives it
// to the source. The caller starts the cache with Store.Run.
func kubeBackend(c config, source *template.Source, logger *slog.Logger, m *metrics.Metrics) (*kube.Manager, error) {
	var restConfig *rest.Config
	var err error
	if c.kubeconfig != "" {
		restConfig, err = clientcmd.BuildConfigFromFlags("", c.kubeconfig)
	} else {
		restConfig, err = rest.InClusterConfig()
	}
	if err != nil {
		return nil, fmt.Errorf("configuration for Kubernetes: %w", err)
	}
	client, confirmClient, err := kubeClients(restConfig)
	if err != nil {
		return nil, fmt.Errorf("client for Kubernetes: %w", err)
	}
	network, err := networkConfig(c, os.Hostname)
	if err != nil {
		return nil, err
	}
	rules, templates := source.Rules()
	warnMaxVolumes(logger, templates, c.maxVolumesTotal)
	// The interface stays nil with the function off: the reaper then
	// continues no delete of a user template.
	var deletes kube.Templates
	if templates {
		store, err := template.NewStore(template.StoreConfig{Client: client, Namespace: c.sandboxNamespace, Logger: logger}, rules)
		if err != nil {
			return nil, err
		}
		source.Templates = store
		deletes = store
	}
	manager, err := kube.New(kube.Config{
		Network:           network,
		Client:            client,
		ConfirmClient:     confirmClient,
		Namespace:         c.sandboxNamespace,
		Image:             c.sandboxImage,
		Policies:          source,
		Templates:         deletes,
		IdleTimeout:       c.idleTimeout,
		MaxLifetime:       c.maxLifetime,
		StartTimeout:      c.startTimeout,
		MaxPerUser:        c.maxPerUser,
		MaxTotal:          c.maxSandboxes,
		MaxVolumesPerUser: c.maxVolumes,
		MaxVolumes:        c.maxVolumesTotal,
		VolumeDeleteDelay: c.volumeDelay,
		Logger:            logger,
		Metrics:           m,
	})
	if err != nil {
		return nil, err
	}
	// Examine the pod of warren itself.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The namespace of this pod, also when the flag has a different value.
	// With a kubeconfig file, warren can manage a different cluster.
	if own := ownNamespace(); c.kubeconfig == "" && own != "" && own == c.sandboxNamespace {
		return nil, fmt.Errorf("warren operates in the sandbox namespace %q. The sandboxes must have a namespace of their own", own)
	}
	// The switch templates.enabled applies only at the start, thus the
	// permission needs no check after a new read of the policy file.
	missing, err := kube.MissingPermissions(ctx, client, c.sandboxNamespace, templates)
	switch {
	case err != nil:
		logger.Warn("warren cannot examine its permissions in the sandbox namespace", "error", err.Error())
	case len(missing) > 0:
		return nil, fmt.Errorf("the service account of warren has not all necessary permissions in the namespace %s. Absent: %s",
			c.sandboxNamespace, strings.Join(missing, ", "))
	}
	if err := kube.SelfCheck(ctx, client, network, os.Getenv("KUBERNETES_SERVICE_HOST"), logger); err != nil {
		return nil, err
	}
	if c.skipNetworkTest {
		logger.Warn("warren does not test if the cluster applies network policies. On a cluster that ignores them, the sandboxes have no network isolation.")
	}
	return manager, nil
}

// networkConfig makes the network settings of the backend. The function
// hostname gives the host name of this process: refer to ownPodName.
func networkConfig(c config, hostname func() (string, error)) (kube.NetworkConfig, error) {
	podLabels, err := parseLabels(c.warrenPodLabels)
	if err != nil {
		return kube.NetworkConfig{}, fmt.Errorf("--warren-pod-labels: %w", err)
	}
	dnsLabels, err := parseLabels(c.dnsPodLabels)
	if err != nil {
		return kube.NetworkConfig{}, fmt.Errorf("--dns-pod-labels: %w", err)
	}
	var dnsPorts []int32
	for _, item := range splitList(c.dnsPorts) {
		n, err := strconv.Atoi(item)
		if err != nil || n < 1 || n > 65535 {
			return kube.NetworkConfig{}, fmt.Errorf("--dns-ports: %q is not a port number", item)
		}
		dnsPorts = append(dnsPorts, int32(n))
	}
	return kube.NetworkConfig{
		WarrenNamespace:      c.warrenNamespace,
		WarrenPodLabels:      podLabels,
		WarrenPodName:        ownPodName(c, hostname),
		IngressCIDRs:         splitList(c.ingressCIDRs),
		DNSNamespace:         c.dnsNamespace,
		DNSPodLabels:         dnsLabels,
		DNSCIDRs:             splitList(c.dnsCIDRs),
		DNSPorts:             dnsPorts,
		BlockedCIDRs:         splitList(c.blockedCIDRs),
		AcceptedPolicies:     splitList(c.acceptedNP),
		AllowOtherPods:       c.allowOtherPods,
		SkipEnforcementCheck: c.skipNetworkTest,
	}, nil
}

// kubeClients makes the two clients for Kubernetes. The client confirm is only
// for the reads of a pod before a request, while the pod watch does not
// operate. It has no limit of the request rate. Such a read has a short time
// limit, and a read that waits for its place in the limit of the other client
// would look like an API server that does not answer. The two clients use the
// same connections.
func kubeClients(restConfig *rest.Config) (client, confirm kubernetes.Interface, err error) {
	limited, noLimit := rest.CopyConfig(restConfig), rest.CopyConfig(restConfig)
	// The default of client-go is 5 requests each second for the process.
	// One start of a sandbox needs 4 requests.
	limited.QPS = 50
	limited.Burst = 100
	// The value 0 is the default of client-go, and a negative value is no
	// limit.
	noLimit.QPS = -1
	if client, err = kubernetes.NewForConfig(limited); err != nil {
		return nil, nil, err
	}
	if confirm, err = kubernetes.NewForConfig(noLimit); err != nil {
		return nil, nil, err
	}
	return client, confirm, nil
}

// ownPodName returns the name of the pod of warren. The name from the
// configuration comes first: a deployment sets it from the field
// metadata.name. The host name of a pod is its name only in the usual
// conditions. For a pod that uses the network of its node, it is the name of
// the node. Kubernetes cuts it to 63 characters, and a pod can set a
// different host name. With a kubeconfig file, warren is possibly not a pod of
// that cluster, thus the host name does not count.
func ownPodName(c config, hostname func() (string, error)) string {
	if c.podName != "" || c.kubeconfig != "" {
		return c.podName
	}
	name, _ := hostname()
	return name
}

// namespaceFile has the namespace of a pod. Kubernetes mounts it with the
// token of the service account.
const namespaceFile = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"

// ownNamespace returns the namespace of this pod, or an empty text if
// warren is not a pod.
func ownNamespace() string {
	data, err := os.ReadFile(namespaceFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// splitList reads a list with commas. Empty items are ignored.
func splitList(s string) []string {
	var out []string
	for _, item := range strings.Split(s, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// parseLabels reads labels in the form key=value with commas.
func parseLabels(s string) (map[string]string, error) {
	out := map[string]string{}
	for _, item := range splitList(s) {
		key, value, found := strings.Cut(item, "=")
		if !found || key == "" || value == "" {
			return nil, fmt.Errorf("%q is not a label in the form key=value", item)
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("the label %q occurs two times", key)
		}
		out[key] = value
	}
	return out, nil
}

func devBackend(c config, logger *slog.Logger) (backend.Backend, error) {
	u, err := url.Parse(c.devUpstreamURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("--dev-upstream-url is not an http or https URL: %q", c.devUpstreamURL)
	}
	if u.Path != "" && u.Path != "/" {
		return nil, errors.New("--dev-upstream-url must not have a path")
	}
	u.Path = ""
	if c.devUpstreamKey == "" {
		return nil, errors.New("--dev-upstream-key-file is necessary with --dev-upstream-url")
	}
	key, err := os.ReadFile(c.devUpstreamKey)
	if err != nil {
		return nil, fmt.Errorf("read upstream key: %w", err)
	}
	k := strings.TrimSpace(string(key))
	if k == "" {
		return nil, errors.New("the upstream key file is empty")
	}
	logger.Warn("DEVELOPMENT MODE: all users share one Open Terminal server. There is no isolation.",
		"upstream", u.String())
	return backend.Static{Server: backend.Target{URL: u, APIKey: k}}, nil
}

// reloadInterval is the time between two checks of the key file and the
// certificate files. Kubernetes changes the files of a mounted Secret when
// the Secret changes.
var reloadInterval = 30 * time.Second

// watchKeys reads the key file again when its content changes. Thus an
// administrator can replace the connection key with no restart.
//
// Warren loaded the keys some time before the start of this function. Thus
// the function first puts the keys of its first read into use: a change
// between the two reads is not lost.
func watchKeys(ctx context.Context, path string, keys *auth.Keys, logger *slog.Logger) {
	digest := func() ([sha256.Size]byte, []string, error) {
		list, err := auth.ReadKeyFile(path)
		return sha256.Sum256([]byte(strings.Join(list, "\n"))), list, err
	}
	last, list, err := digest()
	if err == nil {
		err = keys.Replace(list)
	}
	if err != nil {
		logger.Warn("cannot use the key file. The current keys stay.", "error", err.Error())
	}
	ticker := time.NewTicker(reloadInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now, list, err := digest()
		if err != nil {
			logger.Warn("cannot read the key file. The current keys stay.", "error", err.Error())
			continue
		}
		if now == last {
			continue
		}
		last = now
		if err := keys.Replace(list); err != nil {
			logger.Warn("the new key file is not valid. The current keys stay.", "error", err.Error())
			continue
		}
		logger.Info("connection keys replaced", "keys", keys.Len())
	}
}

// watchPolicies reads the policy file again when its content changes. Thus
// an administrator can change a policy with no restart, and the open
// terminals stay open. If the new file is not valid, the current policies
// stay.
//
// last is the digest of the file content that is in use. The caller gives
// it, thus a change between the first read and the start of this function
// is not lost.
//
// templates holds the template rules, and enabled is the value of the
// switch templates.enabled at the start of warren. Warren reads the switch
// only at its start (docs/specs/06-writable-templates.md, section 4.1): a
// new file with a different value changes no template rule.
//
// idleTimeout and maxLifetime are the values of the flags, for the warnings
// of warnShortLifetime.
func watchPolicies(ctx context.Context, path string, last [sha256.Size]byte, store *policy.Store, templates *template.Source, enabled bool, idleTimeout, maxLifetime time.Duration, logger *slog.Logger) {
	digest := func() ([sha256.Size]byte, []byte, error) {
		data, err := os.ReadFile(path)
		return sha256.Sum256(data), data, err
	}
	ticker := time.NewTicker(reloadInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now, data, err := digest()
		if err != nil {
			logger.Warn("cannot read the policy file. The current policies stay.", "error", err.Error())
			continue
		}
		if now == last {
			continue
		}
		last = now
		set, err := policy.Parse(data)
		if err != nil {
			logger.Error("the new policy file is not valid. The current policies stay.", "error", err.Error())
			continue
		}
		store.Replace(set)
		logger.Info("policies replaced", "policies", len(set.List()))
		applyTemplateRules(set, templates, enabled, logger)
		// The new file can give a file policy the ID of a user
		// template. Before the template cache is complete,
		// reportConflicts writes the records.
		if templates.Templates != nil && templates.Synced() {
			logConflicts(templates, logger)
		}
		policies := withTemplateBase(set.List(), templates)
		warnShortLifetime(logger, policies, idleTimeout, maxLifetime)
		warnUserNamespaceClass(logger, policies)
	}
}

// maxVolumesWarning is the text of the warning of warnMaxVolumes.
const maxVolumesWarning = "user templates are on, and warren has no limit for all volumes. One person can make many templates with a volume each. " +
	"Set --max-volumes, or a ResourceQuota for the sandbox namespace."

// warnMaxVolumes writes one warning when the user templates are on and the
// flag --max-volumes is 0 (docs/specs/06-writable-templates.md, section
// 7.4).
func warnMaxVolumes(logger *slog.Logger, templates bool, maxVolumes int) {
	if templates && maxVolumes == 0 {
		logger.Warn(maxVolumesWarning)
	}
}

// logConflicts writes one error record for each ID that a file policy and a
// ConfigMap of a user template have (docs/specs/06-writable-templates.md,
// section 7.1). The file policy is in use.
func logConflicts(source *template.Source, logger *slog.Logger) {
	for _, id := range source.Conflicts() {
		logger.Error(conflictRecord, "template", id, "configmap", template.ObjectName(id))
	}
}

// conflictRecord is the text of the record of logConflicts.
const conflictRecord = "a file policy and the ConfigMap of a user template have the same ID. Warren uses the file policy. " +
	"If the user template is necessary, change the ID of the policy, and keep the ConfigMap. If it is not necessary, delete the ConfigMap. " +
	"With a new ID of the policy, its sandboxes start with new, empty volumes (docs/templates.md, section 8.4)."

// reportConflicts waits until the template cache is complete, then writes
// the records of logConflicts. It returns when the context ends.
func reportConflicts(ctx context.Context, source *template.Source, logger *slog.Logger) {
	if cache.WaitForCacheSync(ctx.Done(), source.Synced) {
		logConflicts(source, logger)
	}
}

// templatesChanged is the error record for a new value of the switch
// templates.enabled in a file that warren reads again.
const templatesChanged = "templates.enabled changed in the policy file. Start warren again to apply the change."

// applyTemplateRules gives the template rules of a new file to the source,
// after a new read of the file. enabled is the switch of the file at the
// start. If the switch of the new file is different, the function does not
// change, and the template rules of the source stay. The file policies and
// the defaults of the new file apply also then.
//
// The source has rules only with the function on: in development mode the
// switch can be on, and the function is off.
func applyTemplateRules(set *policy.Set, templates *template.Source, enabled bool, logger *slog.Logger) {
	rules := set.TemplateRules()
	if rules.Enabled != enabled {
		logger.Error(templatesChanged)
		return
	}
	if _, on := templates.Rules(); on {
		templates.SetRules(template.NewRules(rules))
	}
}

// templateBaseID is the name of the policy of Rules.Base in a log record.
const templateBaseID = template.BaseID

// withTemplateBase adds the policy of Rules.Base to a list of policies,
// with the user templates on. Thus the warnings of warnShortLifetime are
// also for the settings that each user template gets.
func withTemplateBase(policies []policy.Policy, templates *template.Source) []policy.Policy {
	if rules, on := templates.Rules(); on {
		policies = append(policies, rules.Base(templateBaseID))
	}
	return policies
}

// newTemplateSource reads the switch templates.enabled at the start of
// warren, and makes the source of the template rules. With the switch on,
// the source gets the template rules. In development mode warren has no
// Kubernetes client, and the function is always off. The result enabled is
// the value of the switch in the file, for watchPolicies.
func newTemplateSource(set *policy.Set, store *policy.Store, devMode bool, logger *slog.Logger) (source *template.Source, enabled bool) {
	source = &template.Source{File: store}
	rules := set.TemplateRules()
	switch {
	case !rules.Enabled:
	case devMode:
		logger.Warn("templates.enabled is true in the policy file. User templates are not available in development mode.")
	default:
		source.SetRules(template.NewRules(rules))
	}
	return source, rules.Enabled
}

// warnShortLifetime writes one warning for each policy whose maximum
// lifetime is less than its idle time: the idle time of such a policy never
// applies. It compares the values in effect. A value of 0 turns a function
// off, thus it gives no warning. idleTimeout and maxLifetime are the values
// of the flags, for a policy that sets no value.
func warnShortLifetime(logger *slog.Logger, policies []policy.Policy, idleTimeout, maxLifetime time.Duration) {
	for _, p := range policies {
		idle, life := idleTimeout, maxLifetime
		if p.IdleTimeout != nil {
			idle = *p.IdleTimeout
		}
		if p.MaxLifetime != nil {
			life = *p.MaxLifetime
		}
		if idle > 0 && life > 0 && life < idle {
			logger.Warn("the maximum lifetime of a policy is less than its idle time. The idle time never applies.",
				"policy", p.ID, "maxLifetime", life.String(), "idleTimeout", idle.String())
		}
	}
}

// warnUserNamespaceClass writes one warning for each policy with
// userNamespace: true and a runtime class (docs/specs/07-kata-microvm.md,
// section 5.4). The field template has the policy ID. Warren does not
// refuse the combination. With the user templates on, the list has the
// policy of Rules.Base, with the ID templates.base.
func warnUserNamespaceClass(logger *slog.Logger, policies []policy.Policy) {
	for _, p := range policies {
		if text := p.ClassWarning(); text != "" {
			logger.Warn(text, "template", p.ID)
		}
	}
}

// certLoader reads the TLS certificate again when its files change. Thus a
// renewed certificate needs no restart.
type certLoader struct {
	certFile, keyFile string
	logger            *slog.Logger

	mu      sync.Mutex
	cert    *tls.Certificate
	stamp   string
	checked time.Time
}

func (l *certLoader) fileStamp() string {
	var b strings.Builder
	for _, f := range []string{l.certFile, l.keyFile} {
		if st, err := os.Stat(f); err == nil {
			fmt.Fprintf(&b, "%d:%d;", st.ModTime().UnixNano(), st.Size())
		}
	}
	return b.String()
}

func (l *certLoader) load() error {
	cert, err := tls.LoadX509KeyPair(l.certFile, l.keyFile)
	if err != nil {
		return err
	}
	l.cert = &cert
	return nil
}

func (l *certLoader) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.checked) > reloadInterval {
		l.checked = time.Now()
		if stamp := l.fileStamp(); stamp != l.stamp {
			l.stamp = stamp
			if err := l.load(); err != nil {
				l.logger.Warn("cannot read the new TLS certificate. The current certificate stays.", "error", err.Error())
			} else {
				l.logger.Info("TLS certificate replaced")
			}
		}
	}
	return l.cert, nil
}

// readyzHandler serves the address /readyz of the admin port
// (docs/specs/07-kata-microvm.md, section 5.2.6). After a stop signal, the
// status is 503 with the text "warren stops". If not, the status is 200 when
// readiness reports ready, and 503 when not. The body has each line of
// readiness with a line feed at its end. With readiness nil (development
// mode, no Kubernetes), warren is always ready.
func readyzHandler(draining *atomic.Bool, readiness func() (bool, []string)) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		// After a stop signal, tell Kubernetes to send no more requests.
		if draining.Load() {
			http.Error(w, "warren stops", http.StatusServiceUnavailable)
			return
		}
		ready, lines := true, []string{"ok"}
		if readiness != nil {
			ready, lines = readiness()
		}
		if !ready {
			// http.Error adds the line feed of the last line.
			http.Error(w, strings.Join(lines, "\n"), http.StatusServiceUnavailable)
			return
		}
		var b strings.Builder
		for _, line := range lines {
			b.WriteString(line)
			b.WriteByte('\n')
		}
		_, _ = w.Write([]byte(b.String()))
	}
}

func run(args []string) error {
	c, err := parseFlags(args)
	if errors.Is(err, errVersion) {
		printVersion(os.Stdout)
		return nil
	}
	if err != nil {
		return err
	}
	logger, err := newLogger(c.logLevel)
	if err != nil {
		return err
	}
	keys, err := auth.LoadKeyFile(c.apiKeyFile)
	if err != nil {
		return err
	}
	policyData, err := os.ReadFile(c.policyFile)
	if err != nil {
		return fmt.Errorf("read policy file: %w", err)
	}
	policySet, err := policy.Parse(policyData)
	if err != nil {
		return fmt.Errorf("policy file %s: %w", c.policyFile, err)
	}
	policies := policy.NewStore(policySet)
	templates, templatesEnabled := newTemplateSource(policySet, policies, c.devUpstreamURL != "", logger)
	startPolicies := withTemplateBase(policySet.List(), templates)
	warnShortLifetime(logger, startPolicies, c.idleTimeout, c.maxLifetime)
	warnUserNamespaceClass(logger, startPolicies)
	tools := openapi.Default()
	if c.openAPIFile != "" {
		data, err := os.ReadFile(c.openAPIFile)
		if err != nil {
			return fmt.Errorf("OpenAPI file: %w", err)
		}
		if tools, err = openapi.Parse(data); err != nil {
			return fmt.Errorf("OpenAPI file %s: %w", c.openAPIFile, err)
		}
	}

	metric := metrics.New(version)
	var sandboxes backend.Backend
	var manager *kube.Manager
	var instances api.Instances
	if c.devUpstreamURL != "" {
		if sandboxes, err = devBackend(c, logger); err != nil {
			return err
		}
	} else {
		if manager, err = kubeBackend(c, templates, logger, metric); err != nil {
			return err
		}
		sandboxes, instances = manager, manager
	}

	logger.Warn("warren trusts the identity headers of each client that has the connection key. " +
		"Keep the key secret, and permit network connections to warren only from Open WebUI.")
	if c.tlsCertFile == "" {
		logger.Warn("TLS is off. The connection key goes through the network as clear text.")
	}
	if c.allowSetCookie {
		logger.Warn("allow-set-cookie is on. An application in a sandbox can set cookies for the origin of Open WebUI.")
	}

	px := proxy.New(proxy.Options{
		Keys:           keys,
		Policies:       templates,
		Backend:        sandboxes,
		Logger:         logger,
		AllowSetCookie: c.allowSetCookie,
		OpenAPI:        tools,
		Metrics:        metric,
	})
	// The template data shows the times in effect. A policy that sets no
	// time has the time of the flag.
	management := &api.Handler{
		Policies:     templates,
		Templates:    templates,
		Instances:    instances,
		DefaultImage: c.sandboxImage,
		IdleTimeout:  c.idleTimeout,
		MaxLifetime:  c.maxLifetime,
		Logger:       logger,
	}
	handler := &server.Server{
		Keys:    keys,
		API:     management,
		Proxy:   px,
		Logger:  logger,
		Metrics: metric,
	}
	main := &http.Server{
		Addr:    c.listen,
		Handler: handler,
		// No read or write timeout: uploads, downloads, long requests, and
		// WebSockets have no time limit. The header timeout stops slow
		// clients that send no request.
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
	if c.tlsCertFile != "" {
		loader := &certLoader{certFile: c.tlsCertFile, keyFile: c.tlsKeyFile, logger: logger}
		if err := loader.load(); err != nil {
			return fmt.Errorf("TLS certificate: %w", err)
		}
		loader.stamp, loader.checked = loader.fileStamp(), time.Now()
		main.TLSConfig = &tls.Config{
			MinVersion:     tls.VersionTLS13,
			GetCertificate: loader.get,
			// WebSockets need HTTP/1.1.
			NextProtos: []string{"http/1.1"},
		}
	}

	adminMux := http.NewServeMux()
	ok := func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) }
	adminMux.HandleFunc("GET /healthz", ok)
	var draining atomic.Bool
	var readiness func() (bool, []string)
	if manager != nil {
		readiness = manager.Readiness
	}
	adminMux.HandleFunc("GET /readyz", readyzHandler(&draining, readiness))
	adminMux.Handle("GET /metrics", metric.Handler())
	admin := &http.Server{
		Addr:              c.adminListen,
		Handler:           adminMux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go watchKeys(ctx, c.apiKeyFile, keys, logger)
	go watchPolicies(ctx, c.policyFile, sha256.Sum256(policyData), policies, templates, templatesEnabled, c.idleTimeout, c.maxLifetime, logger)

	errc := make(chan error, 3)
	// The pod cache must operate until the last request is complete. Thus
	// the manager does not stop on the signal. It stops when run returns.
	managerCtx, stopManager := context.WithCancel(context.Background())
	defer stopManager()
	// The template cache starts before the manager, with the context of
	// the manager: the cache must operate until the last request is
	// complete.
	if templates.Templates != nil {
		templates.Templates.Run(managerCtx)
		go reportConflicts(managerCtx, templates, logger)
	}
	if manager != nil {
		go func() {
			if err := manager.Run(managerCtx); err != nil {
				errc <- err
			}
		}()
	}
	go func() {
		logger.Info("listen", "addr", c.listen, "tls", c.tlsCertFile != "",
			"policies", len(policies.List()), "keys", keys.Len(), "version", version)
		if c.tlsCertFile != "" {
			errc <- main.ListenAndServeTLS("", "")
		} else {
			errc <- main.ListenAndServe()
		}
	}()
	go func() {
		logger.Info("admin listen", "addr", c.adminListen)
		errc <- admin.ListenAndServe()
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	// A second signal stops the process immediately.
	stop()
	// The scheduled resets stop now. A reset that deleted a volume makes
	// the new volume in this time. Without the wait, the sandbox would not
	// be in the instance list. The test of the network plugin also stops
	// now, and deletes its pod and its network policy in this time.
	var drained <-chan struct{}
	if manager != nil {
		drained = drainResets(manager, resetDrainWait, logger)
	}
	logger.Info("shutdown", "delay", c.shutdownDelay.String())
	// Kubernetes removes a pod that stops from its Service a short time
	// after the signal. Continue to serve in that time.
	draining.Store(true)
	time.Sleep(c.shutdownDelay)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = admin.Shutdown(shutdownCtx)
	// Close the WebSockets with a close message. Their audit records are
	// written before the process stops.
	if err := px.Shutdown(shutdownCtx); err != nil {
		logger.Warn("some WebSockets did not close in time")
	}
	stopRequests(shutdownCtx, main, handler, logger)
	if drained != nil {
		<-drained
	}
	return nil
}

// stopRequests waits for the open requests until ctx ends. It then closes the
// connections of the requests that stay, and waits for their audit records.
func stopRequests(ctx context.Context, srv *http.Server, handler *server.Server, logger *slog.Logger) {
	if err := srv.Shutdown(ctx); err == nil {
		return
	}
	logger.Warn("some requests did not complete in time")
	_ = srv.Close()
	if !handler.Wait(recordWait) {
		logger.Warn("some audit records of open requests are not complete")
	}
}

// drainer stops the scheduled resets and the test of the network plugin.
// *kube.Manager is a drainer.
type drainer interface {
	Drain(ctx context.Context) error
}

// drainResets calls Drain in a new goroutine, with a context that ends after
// wait. If Drain returns an error, it writes a warning. The channel closes
// when Drain returns, after the warning.
func drainResets(d drainer, wait time.Duration, logger *slog.Logger) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		if err := d.Drain(ctx); err != nil {
			logger.Warn("some scheduled resets did not complete in time")
		}
	}()
	return done
}

func main() {
	if err := run(os.Args[1:]); err != nil && !errors.Is(err, http.ErrServerClosed) {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, "warren:", err)
		os.Exit(1)
	}
}

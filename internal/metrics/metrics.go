// Package metrics has the Prometheus metrics of warren.
package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics is the set of metrics. All methods are safe on a nil pointer, thus
// a component can operate with no metrics.
type Metrics struct {
	registry    *prometheus.Registry
	coldStart   prometheus.Histogram
	reaps       *prometheus.CounterVec
	creates     *prometheus.CounterVec
	proxyErrors *prometheus.CounterVec
	requests    *prometheus.CounterVec
	websockets  prometheus.Gauge
	volumeDels  *prometheus.CounterVec
	resets      *prometheus.CounterVec
}

// New makes the metrics and their registry. The version of the build is the
// label of the metric warren_build_info.
func New(version string) *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		coldStart: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "warren_sandbox_cold_start_seconds",
			Help:    "Time from the start request of a sandbox to its first use.",
			Buckets: []float64{1, 2, 3, 5, 8, 13, 21, 34, 55, 89, 144},
		}),
		reaps: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "warren_sandbox_reaps_total",
			Help: "Sandboxes that warren stopped, by reason.",
		}, []string{"reason"}),
		creates: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "warren_sandbox_creates_total",
			Help: "Start requests for a sandbox, by result.",
		}, []string{"result"}),
		proxyErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "warren_proxy_errors_total",
			Help: "Requests that warren could not send to a sandbox, by kind.",
		}, []string{"kind"}),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "warren_http_requests_total",
			Help: "HTTP requests from Open WebUI, by status class.",
		}, []string{"code"}),
		websockets: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "warren_websockets_open",
			Help: "WebSockets that are open at this time.",
		}),
	}
	m.volumeDels = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "warren_volume_deletes_total",
		Help: "Volumes that warren deleted, by reason.",
	}, []string{"reason"})
	m.resets = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "warren_scheduled_resets_total",
		Help: "Entries of the queue of scheduled resets that a worker ended, by result.",
	}, []string{"result"})
	buildInfo := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "warren_build_info",
		Help: "The version of the build of warren. The value is always 1.",
	}, []string{"version"})
	buildInfo.WithLabelValues(version).Set(1)
	m.registry.MustRegister(m.coldStart, m.reaps, m.creates, m.proxyErrors, m.requests, m.websockets, m.volumeDels, m.resets, buildInfo,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

// SetSandboxCounts registers the function that counts the sandboxes.
func (m *Metrics) SetSandboxCounts(count func() (ready, starting int)) {
	if m == nil {
		return
	}
	desc := prometheus.GaugeOpts{
		Name: "warren_sandboxes",
		Help: "Sandboxes that exist at this time, by state.",
	}
	ready := desc
	ready.ConstLabels = prometheus.Labels{"state": "ready"}
	starting := desc
	starting.ConstLabels = prometheus.Labels{"state": "starting"}
	m.registry.MustRegister(
		prometheus.NewGaugeFunc(ready, func() float64 { r, _ := count(); return float64(r) }),
		prometheus.NewGaugeFunc(starting, func() float64 { _, s := count(); return float64(s) }),
	)
}

// SetVolumeCount registers the function that counts the volumes.
func (m *Metrics) SetVolumeCount(count func() int) {
	if m == nil {
		return
	}
	m.registry.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "warren_volumes",
		Help: "Volumes with the home directory of a sandbox that exist at this time.",
	}, func() float64 { return float64(count()) }))
}

// SetScheduledResetsDue registers the function that gives the number of
// sandboxes that are due for a scheduled reset.
func (m *Metrics) SetScheduledResetsDue(count func() int) {
	if m == nil {
		return
	}
	m.registry.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "warren_scheduled_resets_due",
		Help: "Sandboxes that the last run of the reaper found due for a scheduled reset.",
	}, func() float64 { return float64(count()) }))
}

// SetNetworkTestProven registers the function that gives the result of
// the test of the network plugin for each runtime class in use
// (docs/specs/07-kata-microvm.md, section 5.2.6). The gauge
// warren_network_test_proven has one series for each class of the result:
// the value 1 for a class that has the proof, and 0 for a class that has
// none. The empty label is the class "no value". A class that is not in the
// result has no series.
func (m *Metrics) SetNetworkTestProven(proven func() map[string]bool) {
	if m == nil {
		return
	}
	m.registry.MustRegister(&classCollector{
		desc: prometheus.NewDesc("warren_network_test_proven",
			"1 when the test of the network plugin proved that the cluster applies network policies to a pod of the runtime class, and 0 when not.",
			[]string{"runtime_class"}, nil),
		values: func() map[string]float64 {
			out := map[string]float64{}
			for class, ok := range proven() {
				out[class] = 0
				if ok {
					out[class] = 1
				}
			}
			return out
		},
	})
}

// SetNetworkTestLastResult registers the function that gives the time of the
// last test of the network plugin with a result for each runtime class in use
// (docs/specs/07-kata-microvm.md, section 5.2.6). The gauge
// warren_network_test_last_result_timestamp_seconds has one series for each
// class of the result.
func (m *Metrics) SetNetworkTestLastResult(last func() map[string]time.Time) {
	if m == nil {
		return
	}
	m.registry.MustRegister(&classCollector{
		desc: prometheus.NewDesc("warren_network_test_last_result_timestamp_seconds",
			"The Unix time of the last test of the network plugin that had a result for a pod of the runtime class.",
			[]string{"runtime_class"}, nil),
		values: func() map[string]float64 {
			out := map[string]float64{}
			for class, at := range last() {
				out[class] = float64(at.Unix())
			}
			return out
		},
	})
}

// classCollector gives one series of a gauge for each runtime class of its
// function at each read of the metrics.
type classCollector struct {
	desc   *prometheus.Desc
	values func() map[string]float64
}

func (c *classCollector) Describe(ch chan<- *prometheus.Desc) { ch <- c.desc }

func (c *classCollector) Collect(ch chan<- prometheus.Metric) {
	for class, value := range c.values() {
		ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, value, class)
	}
}

// ScheduledReset counts one entry of the queue of scheduled resets that a
// worker ended. The result is done, dropped, or failed.
func (m *Metrics) ScheduledReset(result string) {
	if m != nil {
		m.resets.WithLabelValues(result).Inc()
	}
}

// VolumeDelete counts one volume that warren deleted.
func (m *Metrics) VolumeDelete(reason string) {
	if m != nil {
		m.volumeDels.WithLabelValues(reason).Inc()
	}
}

// Handler serves the metrics in the Prometheus text format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// ColdStart records the start time of one sandbox.
func (m *Metrics) ColdStart(d time.Duration) {
	if m != nil {
		m.coldStart.Observe(d.Seconds())
	}
}

// Reap counts one sandbox that warren stopped.
func (m *Metrics) Reap(reason string) {
	if m != nil {
		m.reaps.WithLabelValues(reason).Inc()
	}
}

// Create counts one start request.
func (m *Metrics) Create(result string) {
	if m != nil {
		m.creates.WithLabelValues(result).Inc()
	}
}

// ProxyError counts one request that did not get to a sandbox.
func (m *Metrics) ProxyError(kind string) {
	if m != nil {
		m.proxyErrors.WithLabelValues(kind).Inc()
	}
}

// Request counts one HTTP request by its status class, for example "2xx".
func (m *Metrics) Request(status int) {
	if m != nil {
		m.requests.WithLabelValues(strconv.Itoa(status/100) + "xx").Inc()
	}
}

// WebSocketOpened counts a WebSocket that is now open.
func (m *Metrics) WebSocketOpened() {
	if m != nil {
		m.websockets.Inc()
	}
}

// WebSocketClosed counts a WebSocket that is now closed.
func (m *Metrics) WebSocketClosed() {
	if m != nil {
		m.websockets.Dec()
	}
}

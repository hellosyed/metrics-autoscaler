package loop

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/hellosyed/metrics-autoscaler/internal/decide"
)

// Metrics are what the autoscaler says about itself.
type Metrics struct {
	load      prometheus.Gauge
	replicas  *prometheus.GaugeVec
	decisions *prometheus.CounterVec
	scales    *prometheus.CounterVec
	errors    *prometheus.CounterVec
}

// NewMetrics registers the metrics.
func NewMetrics(registry prometheus.Registerer, cfg decide.Config) *Metrics {
	m := &Metrics{
		load: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "autoscaler_load", Help: "The load from the last poll. NaN if it was unknown.",
		}),
		replicas: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "autoscaler_replicas",
			Help: "Replica counts at the last decision: current, wanted by the load, target after all rules, and the bounds min and max.",
		}, []string{"kind"}),
		decisions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "autoscaler_decisions_total", Help: "Decisions by the rule that had the last word.",
		}, []string{"reason"}),
		scales: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "autoscaler_scales_total", Help: "Changes of the replica count that went through.",
		}, []string{"direction"}),
		errors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "autoscaler_errors_total", Help: "Failed requests by what they were sent to. No data counts as a failure.",
		}, []string{"source"}),
	}
	registry.MustRegister(m.load, m.replicas, m.decisions, m.scales, m.errors)

	// Counters start at 0, so that rate() sees the first increase too.
	for _, r := range decide.Reasons {
		m.decisions.WithLabelValues(string(r))
	}
	for _, direction := range []string{"up", "down"} {
		m.scales.WithLabelValues(direction)
	}
	for _, source := range []string{"prometheus", "kubernetes"} {
		m.errors.WithLabelValues(source)
	}
	m.replicas.WithLabelValues("min").Set(float64(cfg.Min))
	m.replicas.WithLabelValues("max").Set(float64(cfg.Max))
	return m
}

func (m *Metrics) observe(d decide.Decision) {
	m.decisions.WithLabelValues(string(d.Reason)).Inc()
	m.replicas.WithLabelValues("current").Set(float64(d.Current))
	m.replicas.WithLabelValues("wanted").Set(float64(d.Wanted))
	m.replicas.WithLabelValues("target").Set(float64(d.Target))
}

func (m *Metrics) scaled(d decide.Decision) {
	direction := "up"
	if d.Target < d.Current {
		direction = "down"
	}
	m.scales.WithLabelValues(direction).Inc()
}

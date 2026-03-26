package metrics

import (
	"fmt"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	httpRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "api",
			Name:      "http_requests_total",
			Help:      "Total number of HTTP requests.",
		},
		[]string{"method", "route", "status_class"},
	)

	httpRequestDurationSeconds = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "api",
			Name:      "http_request_duration_seconds",
			Help:      "HTTP request latency in seconds.",
			Buckets:   prometheus.DefBuckets,
		},
		[]string{"method", "route", "status_class"},
	)

	mlJobsEnqueuedTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "ml",
			Name:      "jobs_enqueued_total",
			Help:      "Total number of ML jobs enqueued.",
		},
		[]string{"trigger"},
	)

	mlJobsQueueDepth = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "ml",
			Name:      "jobs_queue_depth",
			Help:      "Current number of queued ML jobs.",
		},
	)

	mlJobQueueWaitSeconds = prometheus.NewHistogram(
		prometheus.HistogramOpts{
			Namespace: "ml",
			Name:      "job_queue_wait_seconds",
			Help:      "Time spent by ML job in queue before processing starts.",
			Buckets:   prometheus.DefBuckets,
		},
	)

	mlJobRunDurationSeconds = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "ml",
			Name:      "job_run_duration_seconds",
			Help:      "ML job execution duration in seconds.",
			Buckets:   prometheus.DefBuckets,
		},
		[]string{"result", "reason_class"},
	)

	sourceParseRunsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "source",
			Name:      "parse_runs_total",
			Help:      "Total number of source parser runs.",
		},
		[]string{"source_key", "result"},
	)

	sourceParseDurationSeconds = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "source",
			Name:      "parse_duration_seconds",
			Help:      "Duration of source parser runs in seconds.",
			Buckets:   prometheus.DefBuckets,
		},
		[]string{"source_key", "result"},
	)
)

func init() {
	prometheus.MustRegister(
		httpRequestsTotal,
		httpRequestDurationSeconds,
		mlJobsEnqueuedTotal,
		mlJobsQueueDepth,
		mlJobQueueWaitSeconds,
		mlJobRunDurationSeconds,
		sourceParseRunsTotal,
		sourceParseDurationSeconds,
	)
}

func ObserveHTTPRequest(method, route string, statusCode int, duration time.Duration) {
	if route == "" {
		route = "unknown"
	}
	labels := prometheus.Labels{
		"method":       method,
		"route":        route,
		"status_class": statusClass(statusCode),
	}
	httpRequestsTotal.With(labels).Inc()
	httpRequestDurationSeconds.With(labels).Observe(duration.Seconds())
}

func IncMLJobsEnqueued(trigger string) {
	mlJobsEnqueuedTotal.WithLabelValues(trigger).Inc()
}

func SetMLJobsQueueDepth(value float64) {
	mlJobsQueueDepth.Set(value)
}

func AddMLJobsQueueDepth(delta float64) {
	mlJobsQueueDepth.Add(delta)
}

func ObserveMLJobQueueWait(duration time.Duration) {
	mlJobQueueWaitSeconds.Observe(duration.Seconds())
}

func ObserveMLJobRunDuration(duration time.Duration, result, reasonClass string) {
	if reasonClass == "" {
		reasonClass = "none"
	}
	mlJobRunDurationSeconds.WithLabelValues(result, reasonClass).Observe(duration.Seconds())
}

func ObserveSourceParseRun(sourceKey, result string, duration time.Duration) {
	sourceParseRunsTotal.WithLabelValues(sourceKey, result).Inc()
	sourceParseDurationSeconds.WithLabelValues(sourceKey, result).Observe(duration.Seconds())
}

func statusClass(status int) string {
	if status < 100 || status > 599 {
		return "unknown"
	}
	return fmt.Sprintf("%dxx", status/100)
}

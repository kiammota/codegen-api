package main

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type requestMetricKey struct {
	method string
	route  string
	status int
}

type requestMetric struct {
	count         uint64
	durationNanos uint64
}

type requestDurationKey struct {
	method string
	route  string
}

type requestDurationMetric struct {
	count         uint64
	durationNanos uint64
}

type requestMetrics struct {
	mu       sync.RWMutex
	inFlight int64
	requests map[requestMetricKey]requestMetric
}

func newRequestMetrics() *requestMetrics {
	return &requestMetrics{requests: make(map[requestMetricKey]requestMetric)}
}

func (m *requestMetrics) begin() {
	m.mu.Lock()
	m.inFlight++
	m.mu.Unlock()
}

func (m *requestMetrics) observe(method, route string, status int, duration time.Duration, trackInFlight bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if trackInFlight {
		m.inFlight--
	}
	key := requestMetricKey{method: method, route: route, status: status}
	metric := m.requests[key]
	metric.count++
	metric.durationNanos += uint64(duration)
	m.requests[key] = metric
}

// ServeHTTP exposes a small Prometheus-compatible metrics endpoint. Route
// labels use ServeMux patterns rather than raw URLs to avoid unbounded labels
// and leaking owner identifiers into metrics.
func (m *requestMetrics) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	m.mu.RLock()
	inFlight := m.inFlight
	requests := make(map[requestMetricKey]requestMetric, len(m.requests))
	for key, metric := range m.requests {
		requests[key] = metric
	}
	m.mu.RUnlock()

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintln(w, "# HELP codegen_http_requests_total Total HTTP requests handled.")
	fmt.Fprintln(w, "# TYPE codegen_http_requests_total counter")

	keys := make([]requestMetricKey, 0, len(requests))
	for key := range requests {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.method != b.method {
			return a.method < b.method
		}
		if a.route != b.route {
			return a.route < b.route
		}
		return a.status < b.status
	})

	durations := make(map[requestDurationKey]requestDurationMetric)
	for _, key := range keys {
		metric := requests[key]
		labels := fmt.Sprintf("method=%s,route=%s,status=%s",
			strconv.Quote(key.method), strconv.Quote(key.route), strconv.Quote(strconv.Itoa(key.status)))
		fmt.Fprintf(w, "codegen_http_requests_total{%s} %d\n", labels, metric.count)

		durationKey := requestDurationKey{method: key.method, route: key.route}
		duration := durations[durationKey]
		duration.count += metric.count
		duration.durationNanos += metric.durationNanos
		durations[durationKey] = duration
	}

	fmt.Fprintln(w, "# HELP codegen_http_request_duration_seconds Request duration summary.")
	fmt.Fprintln(w, "# TYPE codegen_http_request_duration_seconds summary")
	durationKeys := make([]requestDurationKey, 0, len(durations))
	for key := range durations {
		durationKeys = append(durationKeys, key)
	}
	sort.Slice(durationKeys, func(i, j int) bool {
		if durationKeys[i].method != durationKeys[j].method {
			return durationKeys[i].method < durationKeys[j].method
		}
		return durationKeys[i].route < durationKeys[j].route
	})
	for _, key := range durationKeys {
		metric := durations[key]
		labels := fmt.Sprintf("method=%s,route=%s", strconv.Quote(key.method), strconv.Quote(key.route))
		fmt.Fprintf(w, "codegen_http_request_duration_seconds_sum{%s} %f\n", labels, float64(metric.durationNanos)/float64(time.Second))
		fmt.Fprintf(w, "codegen_http_request_duration_seconds_count{%s} %d\n", labels, metric.count)
	}

	fmt.Fprintln(w, "# HELP codegen_http_requests_in_flight Number of application requests currently being handled; metrics scrapes are excluded.")
	fmt.Fprintln(w, "# TYPE codegen_http_requests_in_flight gauge")
	fmt.Fprintf(w, "codegen_http_requests_in_flight %d\n", inFlight)
}

func routeLabel(r *http.Request) string {
	if r.Pattern != "" {
		return r.Pattern
	}

	// Authentication runs before ServeMux, so rejected requests have no
	// Request.Pattern. Map known paths to fixed templates without exposing
	// dynamic owner values in logs or metric labels.
	switch r.URL.Path {
	case "/codegen":
		return r.Method + " /codegen"
	case "/codegen/raw":
		return r.Method + " /codegen/raw"
	case "/codegen/validate":
		return r.Method + " /codegen/validate"
	case "/metrics":
		return r.Method + " /metrics"
	}
	if r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/codegen/") {
		return "DELETE /codegen/{owner}"
	}
	return "unmatched"
}

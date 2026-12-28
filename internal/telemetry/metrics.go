// Package telemetry provides a dependency-free Prometheus text exposition and
// HTTP instrumentation shared by every Go service.
package telemetry

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Metrics struct {
	service string

	mu          sync.Mutex
	counters    map[string]float64
	durationSum map[string]float64
	durationCnt map[string]int64
}

func New(service string) *Metrics {
	return &Metrics{
		service:     service,
		counters:    map[string]float64{},
		durationSum: map[string]float64{},
		durationCnt: map[string]int64{},
	}
}

func (m *Metrics) Inc(name string) {
	m.Add(name, 1)
}

func (m *Metrics) Add(name string, delta float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counters[name] += delta
}

func (m *Metrics) ObserveMs(name string, milliseconds float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.durationSum[name] += milliseconds
	m.durationCnt[name]++
}

func (m *Metrics) Render() string {
	m.mu.Lock()
	defer m.mu.Unlock()

	var lines []string
	names := make([]string, 0, len(m.counters))
	for name := range m.counters {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		lines = append(lines, fmt.Sprintf("%s{service=%q} %s", name, m.service, strconv.FormatFloat(m.counters[name], 'f', -1, 64)))
	}

	durationNames := make([]string, 0, len(m.durationSum))
	for name := range m.durationSum {
		durationNames = append(durationNames, name)
	}
	sort.Strings(durationNames)
	for _, name := range durationNames {
		lines = append(lines,
			fmt.Sprintf("%s_ms_sum{service=%q} %s", name, m.service, strconv.FormatFloat(m.durationSum[name], 'f', 3, 64)),
			fmt.Sprintf("%s_ms_count{service=%q} %d", name, m.service, m.durationCnt[name]),
		)
	}
	return strings.Join(lines, "\n") + "\n"
}

// Middleware records request count and latency for every HTTP call.
func (m *Metrics) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		w.Header().Set("X-Service", m.service)
		next.ServeHTTP(w, r)
		m.Inc("rag_http_requests_total")
		m.ObserveMs("rag_http_request_duration", float64(time.Since(start).Microseconds())/1000.0)
	})
}

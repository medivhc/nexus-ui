// Package aggregate polls every registered service and builds one dashboard
// snapshot: /healthz (JSON), /metrics (Prometheus text or JSON) and the tail of
// the trace endpoint (NDJSON or plain text).
//
// A failing endpoint never fails the whole report: each source gets its own
// error field and the remaining services keep rendering.
package aggregate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/medivhc/nexus-ui/internal/registry"
)

const (
	DefaultTraceLines = 20
	defaultTimeout    = 3 * time.Second

	healthMaxBytes  = 64 << 10
	metricsMaxBytes = 512 << 10
	traceMaxBytes   = 1 << 20
	maxConcurrency  = 16
)

// Health is the aggregated /healthz view.
type Health struct {
	OK         bool    `json:"ok"`
	StatusCode int     `json:"status_code,omitempty"`
	LatencyMS  float64 `json:"latency_ms"`
	Status     string  `json:"status,omitempty"`
	Version    string  `json:"version,omitempty"`
	Uptime     string  `json:"uptime,omitempty"`
	Excerpt    string  `json:"excerpt,omitempty"`
	Error      string  `json:"error,omitempty"`
}

// MetricsSummary is the small subset the dashboard shows.
type MetricsSummary struct {
	RequestsTotal *float64 `json:"requests_total,omitempty"`
	ErrorsTotal   *float64 `json:"errors_total,omitempty"`
	LatencyP99MS  *float64 `json:"latency_ms_p99,omitempty"`
	Lines         int      `json:"lines"`
}

// Metrics is the aggregated /metrics view.
type Metrics struct {
	StatusCode int            `json:"status_code,omitempty"`
	LatencyMS  float64        `json:"latency_ms"`
	Format     string         `json:"format,omitempty"`
	Summary    MetricsSummary `json:"summary"`
	Error      string         `json:"error,omitempty"`
}

// Trace is the aggregated tail of the trace endpoint.
type Trace struct {
	StatusCode int      `json:"status_code,omitempty"`
	LatencyMS  float64  `json:"latency_ms"`
	Lines      []string `json:"lines"`
	TotalLines int      `json:"total_lines"`
	Truncated  bool     `json:"truncated,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// ServiceStatus is one row of the dashboard.
type ServiceStatus struct {
	Name      string   `json:"name"`
	BaseURL   string   `json:"base_url"`
	Healthy   bool     `json:"healthy"`
	Status    string   `json:"status"` // ok | degraded | down
	Health    Health   `json:"health"`
	Metrics   Metrics  `json:"metrics"`
	Trace     Trace    `json:"trace"`
	Errors    []string `json:"errors,omitempty"`
	CheckedAt string   `json:"checked_at"`
}

// Summary is the top-level counter block.
type Summary struct {
	Total     int `json:"total"`
	Healthy   int `json:"healthy"`
	Unhealthy int `json:"unhealthy"`
	Degraded  int `json:"degraded"`
	Errors    int `json:"errors"`
}

// Report is the body of GET /api/dashboard.
type Report struct {
	GeneratedAt  string          `json:"generated_at"`
	DurationMS   float64         `json:"duration_ms"`
	RegistryPath string          `json:"registry_path,omitempty"`
	Warnings     []string        `json:"warnings,omitempty"`
	Summary      Summary         `json:"summary"`
	Services     []ServiceStatus `json:"services"`
}

// Collector polls services concurrently.
type Collector struct {
	Client     *http.Client
	Timeout    time.Duration
	TraceLines int
	Now        func() time.Time
}

// New returns a collector with the fleet-wide 3s timeout and 20 trace lines.
func New(timeout time.Duration) *Collector {
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	return &Collector{
		Client:     &http.Client{Timeout: timeout},
		Timeout:    timeout,
		TraceLines: DefaultTraceLines,
		Now:        time.Now,
	}
}

// Collect polls all services and returns a partial report when some fail.
func (c *Collector) Collect(ctx context.Context, services []registry.Service) Report {
	start := c.now()
	report := Report{
		GeneratedAt: start.UTC().Format(time.RFC3339Nano),
		Services:    make([]ServiceStatus, len(services)),
	}

	sem := make(chan struct{}, maxConcurrency)
	var wg sync.WaitGroup
	for i, svc := range services {
		wg.Add(1)
		go func(i int, svc registry.Service) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			report.Services[i] = c.collectOne(ctx, svc)
		}(i, svc)
	}
	wg.Wait()

	report.Summary.Total = len(report.Services)
	for _, svc := range report.Services {
		if svc.Healthy {
			report.Summary.Healthy++
		}
		if svc.Status == "degraded" {
			report.Summary.Degraded++
		}
		report.Summary.Errors += len(svc.Errors)
	}
	report.Summary.Unhealthy = report.Summary.Total - report.Summary.Healthy
	report.DurationMS = float64(c.now().Sub(start).Microseconds()) / 1000
	return report
}

func (c *Collector) collectOne(ctx context.Context, svc registry.Service) ServiceStatus {
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}

	var (
		wg sync.WaitGroup
		h  Health
		m  Metrics
		t  Trace
	)
	wg.Add(3)
	go func() { defer wg.Done(); h = c.collectHealth(ctx, svc) }()
	go func() { defer wg.Done(); m = c.collectMetrics(ctx, svc) }()
	go func() { defer wg.Done(); t = c.collectTrace(ctx, svc) }()
	wg.Wait()

	s := ServiceStatus{
		Name:      svc.Name,
		BaseURL:   svc.BaseURL,
		Health:    h,
		Metrics:   m,
		Trace:     t,
		CheckedAt: c.now().UTC().Format(time.RFC3339Nano),
	}
	if h.Error != "" {
		s.Errors = append(s.Errors, "health: "+h.Error)
	}
	if m.Error != "" {
		s.Errors = append(s.Errors, "metrics: "+m.Error)
	}
	if t.Error != "" {
		s.Errors = append(s.Errors, "trace: "+t.Error)
	}

	metricsOK := m.Error == "" && is2xx(m.StatusCode)
	traceOK := t.Error == "" && is2xx(t.StatusCode)
	s.Healthy = h.Error == "" && h.OK

	switch {
	case s.Healthy && metricsOK && traceOK:
		s.Status = "ok"
	case s.Healthy || metricsOK || traceOK:
		s.Status = "degraded"
	default:
		s.Status = "down"
	}
	return s
}

func (c *Collector) collectHealth(ctx context.Context, svc registry.Service) Health {
	f := c.get(ctx, svc.HealthURL(), healthMaxBytes)
	h := Health{StatusCode: f.statusCode, LatencyMS: f.latencyMS}
	if f.err != nil {
		h.Error = f.err.Error()
		return h
	}
	if !is2xx(f.statusCode) {
		h.Error = fmt.Sprintf("HTTP %d", f.statusCode)
	}

	var payload map[string]any
	if err := json.Unmarshal(f.body, &payload); err == nil {
		if v, ok := payload["ok"].(bool); ok {
			h.OK = v
		} else {
			h.OK = is2xx(f.statusCode)
		}
		h.Status = stringify(payload["status"])
		h.Version = stringify(payload["version"])
		h.Uptime = stringify(payload["uptime"])
		if !h.OK && h.Error == "" {
			h.Error = "health 报告 ok=false"
		}
	} else {
		// A 2xx response is still evidence the process is alive.
		h.OK = is2xx(f.statusCode)
		h.Excerpt = excerpt(f.body, 120)
	}
	if !is2xx(f.statusCode) {
		h.OK = false
	}
	return h
}

func (c *Collector) collectMetrics(ctx context.Context, svc registry.Service) Metrics {
	f := c.get(ctx, svc.MetricsURL(), metricsMaxBytes)
	m := Metrics{StatusCode: f.statusCode, LatencyMS: f.latencyMS}
	if f.err != nil {
		m.Error = f.err.Error()
		return m
	}
	if !is2xx(f.statusCode) {
		m.Error = fmt.Sprintf("HTTP %d", f.statusCode)
		return m
	}
	m.Summary, m.Format = summarizeMetrics(f.body)
	return m
}

func (c *Collector) collectTrace(ctx context.Context, svc registry.Service) Trace {
	f := c.get(ctx, svc.TraceURL(), traceMaxBytes+1)
	t := Trace{StatusCode: f.statusCode, LatencyMS: f.latencyMS, Lines: []string{}}
	if f.err != nil {
		t.Error = f.err.Error()
		return t
	}
	if !is2xx(f.statusCode) {
		t.Error = fmt.Sprintf("HTTP %d", f.statusCode)
		return t
	}
	body := f.body
	if len(body) > traceMaxBytes {
		t.Truncated = true
		body = body[:traceMaxBytes]
	}
	t.Lines, t.TotalLines = tailLines(body, c.TraceLines)
	return t
}

type fetchResult struct {
	statusCode int
	body       []byte
	latencyMS  float64
	err        error
}

func (c *Collector) get(ctx context.Context, url string, limit int64) fetchResult {
	start := c.now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fetchResult{latencyMS: elapsedMS(start, c.now()), err: err}
	}
	req.Header.Set("User-Agent", "nexus-ui/i3")
	req.Header.Set("Accept", "application/json, text/plain;q=0.9, */*;q=0.5")

	client := c.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return fetchResult{latencyMS: elapsedMS(start, c.now()), err: err}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	return fetchResult{
		statusCode: resp.StatusCode,
		body:       body,
		latencyMS:  elapsedMS(start, c.now()),
		err:        err,
	}
}

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func elapsedMS(start, end time.Time) float64 {
	return float64(end.Sub(start).Microseconds()) / 1000
}

func is2xx(code int) bool { return code >= 200 && code < 300 }

func excerpt(body []byte, max int) string {
	s := strings.TrimSpace(string(body))
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > max {
		s = s[:max] + "…"
	}
	return s
}

// summarizeMetrics accepts JSON metrics or Prometheus exposition text.
func summarizeMetrics(body []byte) (MetricsSummary, string) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return MetricsSummary{}, "empty"
	}
	if trimmed[0] == '{' {
		var payload map[string]any
		if err := json.Unmarshal(trimmed, &payload); err == nil {
			s := MetricsSummary{Lines: 1}
			if v, ok := findMetric(payload, "requests_total"); ok {
				s.RequestsTotal = &v
			}
			if v, ok := findMetric(payload, "errors_total"); ok {
				s.ErrorsTotal = &v
			}
			if v, ok := findMetric(payload, "latency_ms_p99"); ok {
				s.LatencyP99MS = &v
			}
			return s, "json"
		}
	}
	return summarizePrometheus(string(trimmed))
}

func summarizePrometheus(text string) (MetricsSummary, string) {
	s := MetricsSummary{}
	format := "text"
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			if strings.HasPrefix(line, "# HELP") || strings.HasPrefix(line, "# TYPE") {
				format = "prometheus"
			}
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := fields[0]
		if i := strings.IndexByte(name, '{'); i >= 0 {
			name = name[:i]
		}
		value, err := strconv.ParseFloat(fields[1], 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		s.Lines++
		switch {
		case metricMatches(name, "requests_total"):
			addMetric(&s.RequestsTotal, value)
		case metricMatches(name, "errors_total"):
			addMetric(&s.ErrorsTotal, value)
		case metricMatches(name, "latency_ms_p99"):
			if s.LatencyP99MS == nil || value > *s.LatencyP99MS {
				v := value
				s.LatencyP99MS = &v
			}
		}
	}
	if s.Lines == 0 {
		format = "text"
	}
	return s, format
}

func findMetric(payload map[string]any, want string) (float64, bool) {
	for key, value := range payload {
		if metricMatches(key, want) {
			if f, ok := toFloat(value); ok {
				return f, true
			}
		}
	}
	for _, value := range payload {
		if child, ok := value.(map[string]any); ok {
			if f, ok := findMetric(child, want); ok {
				return f, true
			}
		}
	}
	return 0, false
}

func metricMatches(name, want string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	want = strings.ToLower(want)
	return name == want || strings.HasSuffix(name, "_"+want)
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(n, 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func addMetric(dst **float64, value float64) {
	if *dst == nil {
		v := value
		*dst = &v
		return
	}
	**dst += value
}

// tailLines keeps the last n non-empty lines and reports the total line count.
func tailLines(body []byte, n int) (lines []string, total int) {
	text := strings.ReplaceAll(string(body), "\r\n", "\n")
	parts := strings.Split(text, "\n")
	clean := make([]string, 0, len(parts))
	for _, line := range parts {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		clean = append(clean, line)
	}
	total = len(clean)
	if n > 0 && len(clean) > n {
		clean = clean[len(clean)-n:]
	}
	if clean == nil {
		clean = []string{}
	}
	return clean, total
}

func stringify(v any) string {
	switch value := v.(type) {
	case nil:
		return ""
	case string:
		return value
	case bool:
		return strconv.FormatBool(value)
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	case json.Number:
		return value.String()
	default:
		b, err := json.Marshal(value)
		if err != nil {
			return fmt.Sprint(value)
		}
		return string(b)
	}
}

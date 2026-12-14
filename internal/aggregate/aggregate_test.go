package aggregate

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/nexus-ui/internal/registry"
)

func TestCollectAggregatesAndToleratesPartialFailure(t *testing.T) {
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			fmt.Fprint(w, `{"ok":true,"status":"running","uptime":12.5,"version":"1.2.1"}`)
		case "/metrics":
			fmt.Fprint(w, `# HELP http_requests_total requests
# TYPE http_requests_total counter
http_requests_total{code="200"} 40
http_requests_total{code="500"} 2
app_errors_total 3
worker_latency_ms_p99 123.4
`)
		case "/api/trace/tail":
			for i := 1; i <= 30; i++ {
				fmt.Fprintf(w, "line-%02d\n", i)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer good.Close()

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusServiceUnavailable)
	}))
	defer bad.Close()

	collector := New(2 * time.Second)
	report := collector.Collect(context.Background(), []registry.Service{
		{Name: "good", BaseURL: good.URL, Health: "/healthz", Metrics: "/metrics", Trace: "/api/trace/tail"},
		{Name: "bad", BaseURL: bad.URL, Health: "/healthz", Metrics: "/metrics", Trace: "/api/trace/tail"},
	})

	if report.Summary.Total != 2 || report.Summary.Healthy != 1 || report.Summary.Unhealthy != 1 {
		t.Fatalf("summary = %+v", report.Summary)
	}
	if report.Summary.Errors < 3 {
		t.Fatalf("errors = %d, want >= 3", report.Summary.Errors)
	}

	got := report.Services[0]
	if got.Name != "good" || !got.Healthy || got.Status != "ok" {
		t.Fatalf("good service = %+v", got)
	}
	if got.Health.Version != "1.2.1" || got.Health.Status != "running" {
		t.Fatalf("health = %+v", got.Health)
	}
	if got.Metrics.Summary.RequestsTotal == nil || *got.Metrics.Summary.RequestsTotal != 42 {
		t.Fatalf("requests_total = %v", got.Metrics.Summary.RequestsTotal)
	}
	if got.Metrics.Summary.ErrorsTotal == nil || *got.Metrics.Summary.ErrorsTotal != 3 {
		t.Fatalf("errors_total = %v", got.Metrics.Summary.ErrorsTotal)
	}
	if got.Metrics.Summary.LatencyP99MS == nil || *got.Metrics.Summary.LatencyP99MS != 123.4 {
		t.Fatalf("p99 = %v", got.Metrics.Summary.LatencyP99MS)
	}
	if got.Metrics.Format != "prometheus" {
		t.Fatalf("metrics format = %q", got.Metrics.Format)
	}
	if len(got.Trace.Lines) != DefaultTraceLines {
		t.Fatalf("trace lines = %d, want %d", len(got.Trace.Lines), DefaultTraceLines)
	}
	if got.Trace.Lines[0] != "line-11" || got.Trace.Lines[len(got.Trace.Lines)-1] != "line-30" {
		t.Fatalf("trace tail = %v", got.Trace.Lines)
	}
	if got.Trace.TotalLines != 30 {
		t.Fatalf("trace total = %d", got.Trace.TotalLines)
	}

	failed := report.Services[1]
	if failed.Name != "bad" || failed.Healthy || failed.Status != "down" {
		t.Fatalf("bad service = %+v", failed)
	}
	if len(failed.Errors) != 3 {
		t.Fatalf("bad errors = %v", failed.Errors)
	}
	if failed.Health.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("bad health status = %d", failed.Health.StatusCode)
	}
}

func TestCollectTimeoutIsBounded(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(250 * time.Millisecond)
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer slow.Close()

	collector := New(50 * time.Millisecond)
	start := time.Now()
	report := collector.Collect(context.Background(), []registry.Service{
		{Name: "slow", BaseURL: slow.URL, Health: "/healthz", Metrics: "/metrics", Trace: "/api/trace/tail"},
	})
	elapsed := time.Since(start)

	if elapsed > time.Second {
		t.Fatalf("collect took %v, expected ~50ms", elapsed)
	}
	if report.Summary.Total != 1 || report.Summary.Healthy != 0 {
		t.Fatalf("summary = %+v", report.Summary)
	}
	if len(report.Services[0].Errors) == 0 {
		t.Fatal("expected timeout errors")
	}
}

func TestHealthNonJSONTwoHundredIsAlive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			fmt.Fprint(w, "ok")
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	collector := New(time.Second)
	report := collector.Collect(context.Background(), []registry.Service{
		{Name: "plain", BaseURL: srv.URL, Health: "/healthz", Metrics: "/metrics", Trace: "/trace"},
	})
	svc := report.Services[0]
	if !svc.Healthy || svc.Health.Excerpt != "ok" {
		t.Fatalf("plain health = %+v", svc.Health)
	}
	if svc.Status != "degraded" {
		t.Fatalf("status = %q, want degraded (metrics/trace 404)", svc.Status)
	}
}

func TestSummarizeMetricsJSON(t *testing.T) {
	body := []byte(`{"metrics":{"requests_total":7,"errors_total":1,"latency_ms_p99":9.5}}`)
	summary, format := summarizeMetrics(body)
	if format != "json" {
		t.Fatalf("format = %q", format)
	}
	if summary.RequestsTotal == nil || *summary.RequestsTotal != 7 {
		t.Fatalf("requests = %v", summary.RequestsTotal)
	}
	if summary.ErrorsTotal == nil || *summary.ErrorsTotal != 1 {
		t.Fatalf("errors = %v", summary.ErrorsTotal)
	}
	if summary.LatencyP99MS == nil || *summary.LatencyP99MS != 9.5 {
		t.Fatalf("p99 = %v", summary.LatencyP99MS)
	}
}

func TestSummarizeMetricsIgnoresGarbage(t *testing.T) {
	summary, format := summarizeMetrics([]byte("not a metric\n# only comments\n"))
	if format != "text" {
		t.Fatalf("format = %q", format)
	}
	if summary.Lines != 0 || summary.RequestsTotal != nil {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestTailLinesCRLFAndBlankLines(t *testing.T) {
	body := []byte("a\r\n\r\nb\r\nc\r\n")
	lines, total := tailLines(body, 2)
	if total != 3 || len(lines) != 2 || lines[0] != "b" || lines[1] != "c" {
		t.Fatalf("tailLines = %v (total %d)", lines, total)
	}
	if !strings.Contains(strings.Join(lines, ","), "b,c") {
		t.Fatalf("unexpected lines: %v", lines)
	}
}

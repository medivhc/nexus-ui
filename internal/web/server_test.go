package web

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/medivhc/nexus-ui/internal/aggregate"
)

func TestDashboardRendersHTMLAndJSON(t *testing.T) {
	service := fakeService(t)
	defer service.Close()
	registryPath := writeRegistry(t, service.URL)

	srv := New(Config{
		RegistryPath: registryPath,
		Timeout:      time.Second,
		Version:      "test-version",
		Logger:       discardLogger(),
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / = %d: %s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("content-type = %q", ct)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") {
		t.Fatalf("csp = %q", csp)
	}
	page := string(body)
	for _, want := range []string{"demo", "9.9.9", "trace-one", "trace-two", "requests 7", "正常"} {
		if !strings.Contains(page, want) {
			t.Fatalf("page missing %q:\n%s", want, page)
		}
	}
	if strings.Contains(page, "<style") {
		t.Fatal("page must not use inline <style> (CSP style-src 'self')")
	}

	resp, err = http.Get(ts.URL + "/api/dashboard")
	if err != nil {
		t.Fatal(err)
	}
	var report aggregate.Report
	if err := json.NewDecoder(resp.Body).Decode(&report); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if report.GeneratedAt == "" {
		t.Fatal("generated_at is empty")
	}
	if report.Summary.Total != 1 || report.Summary.Healthy != 1 {
		t.Fatalf("summary = %+v", report.Summary)
	}
	if len(report.Services) != 1 {
		t.Fatalf("services = %d", len(report.Services))
	}
	got := report.Services[0]
	if got.Name != "demo" || !got.Healthy || got.Status != "ok" {
		t.Fatalf("service = %+v", got)
	}
	if got.Health.Version != "9.9.9" {
		t.Fatalf("health = %+v", got.Health)
	}
	if got.Metrics.Summary.RequestsTotal == nil || *got.Metrics.Summary.RequestsTotal != 7 {
		t.Fatalf("metrics = %+v", got.Metrics)
	}
	if len(got.Trace.Lines) != 2 {
		t.Fatalf("trace = %+v", got.Trace)
	}
}

func TestRedispatchForwardsPayloadAndToken(t *testing.T) {
	service := fakeService(t)
	defer service.Close()
	registryPath := writeRegistry(t, service.URL)

	var (
		calls atomic.Int32
		auth  string
		body  string
	)
	platoon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/redispatch" {
			t.Errorf("upstream path = %q", r.URL.Path)
		}
		if r.Method != http.MethodPost {
			t.Errorf("upstream method = %q", r.Method)
		}
		auth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"accepted":true,"run":"run-1"}`)
	}))
	defer platoon.Close()

	srv := New(Config{
		RegistryPath:  registryPath,
		RedispatchURL: platoon.URL + "/api/redispatch",
		Token:         "secret",
		Timeout:       time.Second,
		Logger:        discardLogger(),
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/api/redispatch", "application/json",
		strings.NewReader(`{"work_package":"pkg-42","reason":"manual retry"}`))
	if err != nil {
		t.Fatal(err)
	}
	respBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d: %s", resp.StatusCode, respBody)
	}
	if !strings.Contains(string(respBody), "accepted") {
		t.Fatalf("upstream body not passed through: %s", respBody)
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls = %d", calls.Load())
	}
	if auth != "Bearer secret" {
		t.Fatalf("authorization = %q", auth)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(body), &sent); err != nil {
		t.Fatalf("forwarded body %q: %v", body, err)
	}
	if sent["work_package"] != "pkg-42" || sent["reason"] != "manual retry" {
		t.Fatalf("forwarded payload = %v", sent)
	}
	if len(sent) != 2 {
		t.Fatalf("forwarded payload has extra fields: %v", sent)
	}
}

func TestRedispatchValidationAndUpstreamFailure(t *testing.T) {
	service := fakeService(t)
	defer service.Close()
	registryPath := writeRegistry(t, service.URL)

	var calls atomic.Int32
	platoon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer platoon.Close()

	srv := New(Config{
		RegistryPath:  registryPath,
		RedispatchURL: platoon.URL + "/api/redispatch",
		Timeout:       time.Second,
		Logger:        discardLogger(),
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	cases := []struct {
		name string
		body string
		code int
	}{
		{"invalid json", `{`, http.StatusBadRequest},
		{"missing work_package", `{"reason":"x"}`, http.StatusBadRequest},
		{"blank work_package", `{"work_package":"   ","reason":"x"}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := http.Post(ts.URL+"/api/redispatch", "application/json", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.code {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.code)
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid payloads reached upstream %d times", calls.Load())
	}

	dead := New(Config{
		RegistryPath:  registryPath,
		RedispatchURL: "http://127.0.0.1:1/api/redispatch",
		Timeout:       time.Second,
		Logger:        discardLogger(),
	})
	deadTS := httptest.NewServer(dead)
	defer deadTS.Close()
	resp, err := http.Post(deadTS.URL+"/api/redispatch", "application/json",
		strings.NewReader(`{"work_package":"pkg-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("upstream failure status = %d, want 502", resp.StatusCode)
	}
}

func TestMethodAndNotFound(t *testing.T) {
	service := fakeService(t)
	defer service.Close()
	registryPath := writeRegistry(t, service.URL)

	srv := New(Config{
		RegistryPath: registryPath,
		Timeout:      time.Second,
		Logger:       discardLogger(),
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	cases := []struct {
		method string
		path   string
		status int
		allow  string
	}{
		{http.MethodPost, "/api/dashboard", http.StatusMethodNotAllowed, "GET, HEAD"},
		{http.MethodPut, "/", http.StatusMethodNotAllowed, "GET, HEAD"},
		{http.MethodGet, "/api/redispatch", http.StatusMethodNotAllowed, "POST"},
		{http.MethodPost, "/healthz", http.StatusMethodNotAllowed, "GET, HEAD"},
		{http.MethodPatch, "/assets/app.css", http.StatusMethodNotAllowed, "GET, HEAD"},
		{http.MethodGet, "/nope", http.StatusNotFound, ""},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, ts.URL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.status)
			}
			if tc.allow != "" && resp.Header.Get("Allow") != tc.allow {
				t.Fatalf("allow = %q, want %q", resp.Header.Get("Allow"), tc.allow)
			}
		})
	}

	resp, err := http.Head(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HEAD / = %d", resp.StatusCode)
	}
}

func TestMissingRegistryDoesNotBlankThePage(t *testing.T) {
	srv := New(Config{
		RegistryPath: filepath.Join(t.TempDir(), "missing.md"),
		Timeout:      time.Second,
		Logger:       discardLogger(),
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / = %d", resp.StatusCode)
	}
	if !strings.Contains(string(body), "没有可展示的服务") || !strings.Contains(string(body), "注册表不可读") {
		t.Fatalf("expected empty state and warning, got:\n%s", body)
	}

	resp, err = http.Get(ts.URL + "/api/dashboard")
	if err != nil {
		t.Fatal(err)
	}
	var report aggregate.Report
	if err := json.NewDecoder(resp.Body).Decode(&report); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if report.Summary.Total != 0 || len(report.Warnings) == 0 {
		t.Fatalf("report = %+v", report)
	}
}

func fakeService(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"ok":true,"status":"running","uptime":42,"version":"9.9.9"}`)
		case "/metrics":
			w.Header().Set("Content-Type", "text/plain; version=0.0.4")
			fmt.Fprint(w, "requests_total 7\nerrors_total 0\nlatency_ms_p99 12.5\n")
		case "/api/trace/tail":
			fmt.Fprint(w, "trace-one\ntrace-two\n")
		default:
			http.NotFound(w, r)
		}
	}))
}

func writeRegistry(t *testing.T, baseURL string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "registry.md")
	doc := "# test registry\n\n```yaml\nservices:\n  - name: demo\n    base_url: " + baseURL +
		"\n    health: /healthz\n    metrics: /metrics\n    trace: /api/trace/tail\n```\n"
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func discardLogger() *log.Logger {
	return log.New(io.Discard, "", 0)
}

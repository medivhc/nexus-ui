package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/medivhc/nexus-ui/internal/aggregate"
	"github.com/medivhc/nexus-ui/internal/registry"
)

// DefaultRedispatchURL points at a local platoon instance.
const DefaultRedispatchURL = "http://127.0.0.1:8080/api/redispatch"

//go:embed templates/dashboard.html assets/app.css
var files embed.FS

// Config assembles the dashboard server. Zero values are replaced by defaults.
type Config struct {
	RegistryPath  string
	Registry      registry.Loader
	RedispatchURL string
	Token         string
	Timeout       time.Duration
	TraceLines    int
	Version       string
	HTTPClient    *http.Client
	Logger        *log.Logger
}

// Server serves the dashboard, the JSON API and one redispatch endpoint.
type Server struct {
	cfg       Config
	loader    registry.Loader
	collector *aggregate.Collector
	client    *http.Client
	logger    *log.Logger
	tmpl      *template.Template
}

func New(cfg Config) *Server {
	if cfg.RegistryPath == "" {
		cfg.RegistryPath = registry.DefaultPath
	}
	if cfg.Registry == nil {
		cfg.Registry = registry.NewFileSource(cfg.RegistryPath)
	}
	if cfg.RedispatchURL == "" {
		cfg.RedispatchURL = DefaultRedispatchURL
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 3 * time.Second
	}
	if cfg.TraceLines <= 0 {
		cfg.TraceLines = aggregate.DefaultTraceLines
	}
	if cfg.Logger == nil {
		cfg.Logger = log.Default()
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}

	collector := aggregate.New(cfg.Timeout)
	collector.TraceLines = cfg.TraceLines

	return &Server{
		cfg:       cfg,
		loader:    cfg.Registry,
		collector: collector,
		client:    cfg.HTTPClient,
		logger:    cfg.Logger,
		tmpl:      template.Must(template.ParseFS(files, "templates/dashboard.html")),
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w)

	switch r.URL.Path {
	case "/":
		s.allow(w, r, []string{http.MethodGet, http.MethodHead}, s.handleDashboard)
	case "/api/dashboard":
		s.allow(w, r, []string{http.MethodGet, http.MethodHead}, s.handleAPIDashboard)
	case "/api/redispatch":
		s.allow(w, r, []string{http.MethodPost}, s.handleRedispatch)
	case "/healthz":
		s.allow(w, r, []string{http.MethodGet, http.MethodHead}, s.handleHealth)
	case "/assets/app.css":
		s.allow(w, r, []string{http.MethodGet, http.MethodHead}, s.handleCSS)
	default:
		writeError(w, r, http.StatusNotFound, "not_found", "页面不存在")
	}
}

func (s *Server) allow(w http.ResponseWriter, r *http.Request, methods []string, fn http.HandlerFunc) {
	for _, m := range methods {
		if r.Method == m {
			fn(w, r)
			return
		}
	}
	w.Header().Set("Allow", strings.Join(methods, ", "))
	writeError(w, r, http.StatusMethodNotAllowed, "method_not_allowed",
		"仅支持 "+strings.Join(methods, " / "))
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	report := s.report(r.Context())
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, "dashboard.html", buildView(report, s.cfg.Version)); err != nil {
		s.logger.Printf("render dashboard: %v", err)
		writeError(w, r, http.StatusInternalServerError, "render_failed", "页面渲染失败")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeBody(w, r, http.StatusOK, "text/html; charset=utf-8", buf.Bytes())
}

func (s *Server) handleAPIDashboard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, r, http.StatusOK, s.report(r.Context()))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, r, http.StatusOK, map[string]any{
		"ok":      true,
		"status":  "ok",
		"version": s.cfg.Version,
		"time":    time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleCSS(w http.ResponseWriter, r *http.Request) {
	css, err := files.ReadFile("assets/app.css")
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "asset_missing", "样式文件缺失")
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeBody(w, r, http.StatusOK, "text/css; charset=utf-8", css)
}

func (s *Server) report(ctx context.Context) aggregate.Report {
	reg, warnings := s.loader.Load()
	report := s.collector.Collect(ctx, reg.Services)
	report.RegistryPath = reg.Path
	if report.RegistryPath == "" {
		report.RegistryPath = s.cfg.RegistryPath
	}
	report.Warnings = warnings
	return report
}

type redispatchPayload struct {
	WorkPackage string `json:"work_package"`
	Reason      string `json:"reason"`
}

func (s *Server) handleRedispatch(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()

	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10+1))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", "读取请求体失败")
		return
	}
	if len(body) > 64<<10 {
		writeError(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", "请求体超过 64 KiB")
		return
	}

	var payload redispatchPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		writeError(w, r, http.StatusBadRequest, "invalid_json", "请求体必须是 JSON")
		return
	}
	payload.WorkPackage = strings.TrimSpace(payload.WorkPackage)
	payload.Reason = strings.TrimSpace(payload.Reason)
	if payload.WorkPackage == "" {
		writeError(w, r, http.StatusBadRequest, "invalid_payload", "work_package 不能为空")
		return
	}

	forward, err := json.Marshal(payload)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "encode_failed", "无法编码请求")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.RedispatchURL, bytes.NewReader(forward))
	if err != nil {
		writeError(w, r, http.StatusBadGateway, "upstream_unreachable", err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "nexus-ui/i3")
	if s.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.cfg.Token)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		s.logger.Printf("redispatch %q: upstream error: %v", payload.WorkPackage, err)
		writeError(w, r, http.StatusBadGateway, "upstream_unreachable", "无法连接 platoon 重派接口")
		return
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		writeError(w, r, http.StatusBadGateway, "upstream_read_failed", "读取上游响应失败")
		return
	}
	if len(bytes.TrimSpace(respBody)) == 0 && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotModified {
		respBody = []byte(fmt.Sprintf(`{"ok":true,"upstream_status":%d}`, resp.StatusCode))
	}

	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/json; charset=utf-8"
	}
	s.logger.Printf("redispatch %q: upstream status %d", payload.WorkPackage, resp.StatusCode)
	w.Header().Set("Cache-Control", "no-store")
	writeBody(w, r, resp.StatusCode, contentType, respBody)
}

func setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Permissions-Policy", "geolocation=(), camera=(), microphone=()")
	h.Set("Content-Security-Policy",
		"default-src 'none'; style-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
}

type errorEnvelope struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	writeJSON(w, r, status, errorEnvelope{Error: errorDetail{Code: code, Message: message}})
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		body = []byte(`{"error":{"code":"encode_failed","message":"JSON 编码失败"}}`)
		status = http.StatusInternalServerError
	}
	writeBody(w, r, status, "application/json; charset=utf-8", body)
}

func writeBody(w http.ResponseWriter, r *http.Request, status int, contentType string, body []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

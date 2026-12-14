package web

import (
	"fmt"
	"strings"

	"github.com/medivhc/nexus-ui/internal/aggregate"
)

type pageView struct {
	GeneratedAt  string
	Duration     string
	RegistryPath string
	Version      string
	Summary      aggregate.Summary
	Warnings     []string
	Empty        bool
	Services     []serviceView
}

type serviceView struct {
	Index       int
	Name        string
	BaseURL     string
	Status      string
	StatusClass string
	StatusLabel string
	HealthLine  string
	VersionLine string
	MetricsLine string
	TraceMeta   string
	TraceEmpty  string
	TraceLines  []string
	Errors      []string
}

func buildView(report aggregate.Report, version string) pageView {
	view := pageView{
		GeneratedAt:  report.GeneratedAt,
		Duration:     fmt.Sprintf("%.1f ms", report.DurationMS),
		RegistryPath: report.RegistryPath,
		Version:      version,
		Summary:      report.Summary,
		Warnings:     report.Warnings,
		Empty:        len(report.Services) == 0,
		Services:     make([]serviceView, 0, len(report.Services)),
	}

	for i, svc := range report.Services {
		class, label := statusPresentation(svc.Status)
		view.Services = append(view.Services, serviceView{
			Index:       i,
			Name:        svc.Name,
			BaseURL:     svc.BaseURL,
			Status:      svc.Status,
			StatusClass: class,
			StatusLabel: label,
			HealthLine:  healthLine(svc.Health),
			VersionLine: versionLine(svc.Health),
			MetricsLine: metricsLine(svc.Metrics),
			TraceMeta:   traceMeta(svc.Trace),
			TraceEmpty:  traceEmpty(svc.Trace),
			TraceLines:  svc.Trace.Lines,
			Errors:      svc.Errors,
		})
	}
	return view
}

func statusPresentation(status string) (class, label string) {
	switch status {
	case "ok":
		return "ok", "正常"
	case "degraded":
		return "degraded", "降级"
	default:
		return "down", "故障"
	}
}

func healthLine(h aggregate.Health) string {
	state := "异常"
	if h.OK {
		state = "OK"
	}
	parts := []string{state}
	if h.StatusCode > 0 {
		parts = append(parts, fmt.Sprintf("HTTP %d", h.StatusCode))
	}
	parts = append(parts, fmt.Sprintf("%.1f ms", h.LatencyMS))
	if h.Error != "" {
		parts = append(parts, h.Error)
	}
	return strings.Join(parts, " · ")
}

func versionLine(h aggregate.Health) string {
	parts := make([]string, 0, 3)
	if h.Version != "" {
		parts = append(parts, h.Version)
	}
	if h.Status != "" {
		parts = append(parts, h.Status)
	}
	if h.Uptime != "" {
		parts = append(parts, "uptime "+h.Uptime)
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, " · ")
}

func metricsLine(m aggregate.Metrics) string {
	if m.Error != "" {
		return "失败 · " + m.Error
	}
	summary := m.Summary
	parts := make([]string, 0, 3)
	if summary.RequestsTotal != nil {
		parts = append(parts, "requests "+formatNumber(*summary.RequestsTotal, 0))
	}
	if summary.ErrorsTotal != nil {
		parts = append(parts, "errors "+formatNumber(*summary.ErrorsTotal, 0))
	}
	if summary.LatencyP99MS != nil {
		parts = append(parts, "p99 "+formatNumber(*summary.LatencyP99MS, 1)+" ms")
	}
	if len(parts) == 0 {
		if summary.Lines == 0 {
			return "无指标"
		}
		return fmt.Sprintf("%d 行指标（未识别 requests/errors/p99）", summary.Lines)
	}
	return strings.Join(parts, " · ")
}

func traceMeta(t aggregate.Trace) string {
	if t.Error != "" || len(t.Lines) == 0 {
		return ""
	}
	meta := fmt.Sprintf("最后 %d / %d 行", len(t.Lines), t.TotalLines)
	if t.Truncated {
		meta += " · 响应已截断"
	}
	return meta
}

func traceEmpty(t aggregate.Trace) string {
	if t.Error != "" {
		return "获取失败：" + t.Error
	}
	return "无 trace 数据"
}

func formatNumber(v float64, decimals int) string {
	return fmt.Sprintf("%.*f", decimals, v)
}

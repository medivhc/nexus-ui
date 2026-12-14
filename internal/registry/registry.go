// Package registry reads the fleet integration registry from Markdown.
//
// The registry is an ordinary Markdown document that contains one or more
// fenced ```yaml blocks:
//
//	```yaml
//	services:
//	  - name: platoon
//	    base_url: http://127.0.0.1:8080
//	    health: /healthz
//	    metrics: /metrics
//	    trace: /api/trace/tail
//	```
//
// Only the small YAML subset needed for a list of mappings is supported, so the
// binary stays dependency free. Unknown keys are ignored and malformed entries
// become warnings instead of taking the whole dashboard down.
package registry

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
)

const (
	// DefaultPath is used when neither -registry nor NEXUS_REGISTRY is set.
	DefaultPath = "docs/integration-registry.md"

	DefaultHealthPath  = "/healthz"
	DefaultMetricsPath = "/metrics"
	DefaultTracePath   = "/api/trace/tail"
)

// Service is one entry from the integration registry.
type Service struct {
	Name    string `json:"name"`
	BaseURL string `json:"base_url"`
	Health  string `json:"health"`
	Metrics string `json:"metrics"`
	Trace   string `json:"trace"`
}

// Endpoint resolves a registry path (or an absolute URL) against BaseURL.
func (s Service) Endpoint(path string) string {
	p := strings.TrimSpace(path)
	base := strings.TrimRight(strings.TrimSpace(s.BaseURL), "/")
	if p == "" {
		return base
	}
	if strings.Contains(p, "://") {
		return p
	}
	return base + "/" + strings.TrimLeft(p, "/")
}

func (s Service) HealthURL() string  { return s.Endpoint(s.Health) }
func (s Service) MetricsURL() string { return s.Endpoint(s.Metrics) }
func (s Service) TraceURL() string   { return s.Endpoint(s.Trace) }

// Registry is the parsed document plus non-fatal warnings.
type Registry struct {
	Path     string    `json:"path,omitempty"`
	Services []Service `json:"services"`
	Warnings []string  `json:"warnings,omitempty"`
}

// Loader supplies the current registry. Implementations may cache a last-good
// copy so a broken file does not blank the dashboard.
type Loader interface {
	Load() (reg *Registry, warnings []string)
}

// FileSource re-reads the registry on every Load call and falls back to the
// last successfully parsed copy when the file becomes unreadable.
type FileSource struct {
	Path string

	mu   sync.Mutex
	last *Registry
}

func NewFileSource(path string) *FileSource {
	return &FileSource{Path: path}
}

func (s *FileSource) Load() (*Registry, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	reg, err := Load(s.Path)
	if err != nil {
		warnings := []string{fmt.Sprintf("注册表不可读（%s）：%v", s.Path, err)}
		if s.last != nil {
			return s.last, append(warnings, "沿用上次成功读取的注册表快照")
		}
		return &Registry{Path: s.Path, Services: []Service{}}, warnings
	}
	if len(reg.Services) == 0 && len(reg.Warnings) > 0 && s.last != nil {
		warnings := append([]string(nil), reg.Warnings...)
		return s.last, append(warnings, "新注册表没有有效条目，沿用上次成功读取的快照")
	}
	s.last = reg
	return reg, append([]string(nil), reg.Warnings...)
}

// Load reads and parses a Markdown registry file. A read failure is returned as
// an error; YAML problems are reported through Registry.Warnings.
func Load(path string) (*Registry, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	reg := ParseMarkdown(string(b))
	reg.Path = path
	return reg, nil
}

// ParseMarkdown extracts every ```yaml block and merges their service lists.
func ParseMarkdown(doc string) *Registry {
	reg := &Registry{Services: []Service{}}
	blocks := yamlBlocks(doc)
	if len(blocks) == 0 {
		reg.Warnings = append(reg.Warnings, "未找到 ```yaml 代码块")
		return reg
	}

	var raw []Service
	for i, block := range blocks {
		services, warnings := parseBlock(block)
		for _, w := range warnings {
			reg.Warnings = append(reg.Warnings, fmt.Sprintf("yaml 块 %d：%s", i+1, w))
		}
		raw = append(raw, services...)
	}
	reg.Services = validateServices(raw, &reg.Warnings)
	if len(reg.Services) == 0 && len(reg.Warnings) == 0 {
		reg.Warnings = append(reg.Warnings, "注册表中没有服务条目")
	}
	return reg
}

func yamlBlocks(md string) []string {
	var blocks []string
	var cur []string
	inBlock := false
	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimSpace(line)
		if !inBlock {
			if isYAMLFence(trimmed) {
				inBlock = true
				cur = nil
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			blocks = append(blocks, strings.Join(cur, "\n"))
			inBlock = false
			cur = nil
			continue
		}
		cur = append(cur, line)
	}
	if inBlock {
		// Tolerate a missing closing fence at EOF.
		blocks = append(blocks, strings.Join(cur, "\n"))
	}
	return blocks
}

func isYAMLFence(trimmed string) bool {
	if !strings.HasPrefix(trimmed, "```") {
		return false
	}
	lang := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "```")))
	return lang == "yaml" || lang == "yml"
}

func parseBlock(block string) (services []Service, warnings []string) {
	var cur *Service
	inServices := false

	flush := func() {
		if cur != nil {
			services = append(services, *cur)
			cur = nil
		}
	}

	for i, raw := range strings.Split(block, "\n") {
		line := strings.TrimRight(raw, " \t\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if strings.Contains(line[:indent], "\t") {
			warnings = append(warnings, fmt.Sprintf("第 %d 行含制表符缩进", i+1))
		}

		key, value, ok := splitKV(trimmed)

		if !inServices {
			if ok && strings.EqualFold(key, "services") {
				inServices = true
				rest := stripComment(value)
				if rest != "" && rest != "[]" {
					warnings = append(warnings,
						fmt.Sprintf("第 %d 行：services 只支持 YAML 列表", i+1))
				}
			}
			continue
		}

		// A top-level key ends the services list.
		if indent == 0 && !strings.HasPrefix(trimmed, "-") {
			flush()
			inServices = false
			if ok && strings.EqualFold(key, "services") {
				inServices = true
			}
			continue
		}

		if strings.HasPrefix(trimmed, "-") {
			flush()
			cur = &Service{}
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
			if rest == "" {
				continue
			}
			k, v, ok := splitKV(rest)
			if !ok {
				warnings = append(warnings,
					fmt.Sprintf("第 %d 行：无法解析服务条目 %q", i+1, rest))
				cur = nil
				continue
			}
			setField(cur, k, v)
			continue
		}

		if cur == nil {
			warnings = append(warnings, fmt.Sprintf("第 %d 行：不属于任何服务条目，已忽略", i+1))
			continue
		}
		if !ok {
			warnings = append(warnings, fmt.Sprintf("第 %d 行：无法解析 %q", i+1, trimmed))
			continue
		}
		setField(cur, key, value)
	}

	flush()
	return services, warnings
}

func splitKV(s string) (key, value string, ok bool) {
	i := strings.IndexByte(s, ':')
	if i <= 0 {
		return "", "", false
	}
	key = strings.TrimSpace(s[:i])
	if key == "" || strings.ContainsAny(key, " \t[]{}\"'") {
		return "", "", false
	}
	return key, strings.TrimSpace(s[i+1:]), true
}

func stripComment(v string) string {
	inSingle, inDouble := false, false
	for i, r := range v {
		switch r {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble && (i == 0 || v[i-1] == ' ' || v[i-1] == '\t') {
				return strings.TrimSpace(v[:i])
			}
		}
	}
	return strings.TrimSpace(v)
}

func unquote(v string) string {
	v = strings.TrimSpace(v)
	if len(v) < 2 {
		return v
	}
	if v[0] == '"' && v[len(v)-1] == '"' {
		if u, err := strconv.Unquote(v); err == nil {
			return u
		}
		return v[1 : len(v)-1]
	}
	if v[0] == '\'' && v[len(v)-1] == '\'' {
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
	}
	return v
}

func setField(s *Service, key, value string) {
	v := unquote(stripComment(value))
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "name":
		s.Name = v
	case "base_url", "base-url", "baseurl":
		s.BaseURL = v
	case "health", "healthz", "health_path":
		s.Health = v
	case "metrics", "metrics_path":
		s.Metrics = v
	case "trace", "trace_path", "trace_url":
		s.Trace = v
	}
}

func validateServices(in []Service, warnings *[]string) []Service {
	out := make([]Service, 0, len(in))
	seen := make(map[string]bool, len(in))

	for _, svc := range in {
		svc.Name = strings.TrimSpace(svc.Name)
		svc.BaseURL = strings.TrimRight(strings.TrimSpace(svc.BaseURL), "/")

		if svc.Name == "" {
			*warnings = append(*warnings, "服务缺少 name，已跳过")
			continue
		}
		if seen[svc.Name] {
			*warnings = append(*warnings, fmt.Sprintf("服务 %q 重复，保留首次出现", svc.Name))
			continue
		}
		if !validBaseURL(svc.BaseURL) {
			*warnings = append(*warnings,
				fmt.Sprintf("服务 %q 的 base_url %q 无效，已跳过", svc.Name, svc.BaseURL))
			continue
		}

		svc.Health = pathOrDefault(svc.Health, DefaultHealthPath)
		svc.Metrics = pathOrDefault(svc.Metrics, DefaultMetricsPath)
		svc.Trace = pathOrDefault(svc.Trace, DefaultTracePath)

		seen[svc.Name] = true
		out = append(out, svc)
	}
	return out
}

func pathOrDefault(p, def string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return def
	}
	if strings.Contains(p, "://") {
		return p
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

func validBaseURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

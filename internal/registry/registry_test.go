package registry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleDoc = `# 集成注册表

说明文字不属于注册表内容。

` + "```yaml" + `
services:
  # 第一条：显式路径
  - name: platoon
    base_url: http://127.0.0.1:8080/
    health: /healthz
    metrics: /metrics
    trace: /api/trace/tail

  - name: tracekit
    base_url: "http://127.0.0.1:9000"
` + "```" + `

其他文档内容。
`

func TestParseMarkdownYAML(t *testing.T) {
	reg := ParseMarkdown(sampleDoc)
	if len(reg.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", reg.Warnings)
	}
	if len(reg.Services) != 2 {
		t.Fatalf("services = %d, want 2", len(reg.Services))
	}

	platoon := reg.Services[0]
	if platoon.Name != "platoon" {
		t.Fatalf("name = %q", platoon.Name)
	}
	if platoon.BaseURL != "http://127.0.0.1:8080" {
		t.Fatalf("base_url = %q", platoon.BaseURL)
	}
	if got, want := platoon.HealthURL(), "http://127.0.0.1:8080/healthz"; got != want {
		t.Fatalf("health url = %q, want %q", got, want)
	}
	if got, want := platoon.TraceURL(), "http://127.0.0.1:8080/api/trace/tail"; got != want {
		t.Fatalf("trace url = %q, want %q", got, want)
	}

	tracekit := reg.Services[1]
	if tracekit.Health != DefaultHealthPath || tracekit.Metrics != DefaultMetricsPath || tracekit.Trace != DefaultTracePath {
		t.Fatalf("defaults not applied: %+v", tracekit)
	}
	if got, want := tracekit.MetricsURL(), "http://127.0.0.1:9000/metrics"; got != want {
		t.Fatalf("metrics url = %q, want %q", got, want)
	}
}

func TestParseMarkdownMultipleBlocksAndAbsoluteURL(t *testing.T) {
	doc := "```yaml\nservices:\n  - name: a\n    base_url: http://127.0.0.1:1\n    trace: https://trace.example/tail\n```\n" +
		"```yml\nservices:\n  - name: b\n    base_url: http://127.0.0.1:2\n```\n"
	reg := ParseMarkdown(doc)
	if len(reg.Services) != 2 {
		t.Fatalf("services = %d, want 2 (%v)", len(reg.Services), reg.Warnings)
	}
	if got := reg.Services[0].TraceURL(); got != "https://trace.example/tail" {
		t.Fatalf("absolute trace url = %q", got)
	}
	if reg.Services[1].Health != DefaultHealthPath {
		t.Fatalf("second block defaults missing: %+v", reg.Services[1])
	}
}

func TestParseMarkdownEmpty(t *testing.T) {
	cases := map[string]string{
		"empty doc":     "",
		"no yaml block": "# 只有说明，没有代码块\n",
		"empty block":   "```yaml\n```\n",
		"empty list":    "```yaml\nservices: []\n```\n",
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			reg := ParseMarkdown(doc)
			if len(reg.Services) != 0 {
				t.Fatalf("services = %d, want 0", len(reg.Services))
			}
			if len(reg.Warnings) == 0 {
				t.Fatalf("expected a warning for empty registry")
			}
		})
	}
}

func TestParseMarkdownBadYAML(t *testing.T) {
	doc := "```yaml\n" +
		"services: [oops\n" +
		"  - name: broken\n" +
		"    base_url: not-a-url\n" +
		"  - base_url: http://127.0.0.1:1\n" +
		"  this line has no colon\n" +
		"```\n"
	reg := ParseMarkdown(doc)
	if len(reg.Services) != 0 {
		t.Fatalf("services = %d, want 0", len(reg.Services))
	}
	if len(reg.Warnings) < 3 {
		t.Fatalf("warnings = %v, want at least 3", reg.Warnings)
	}
}

func TestParseMarkdownDuplicateSkipped(t *testing.T) {
	doc := "```yaml\nservices:\n  - name: dup\n    base_url: http://127.0.0.1:1\n  - name: dup\n    base_url: http://127.0.0.1:2\n```\n"
	reg := ParseMarkdown(doc)
	if len(reg.Services) != 1 {
		t.Fatalf("services = %d, want 1", len(reg.Services))
	}
	if reg.Services[0].BaseURL != "http://127.0.0.1:1" {
		t.Fatalf("kept %q, want first entry", reg.Services[0].BaseURL)
	}
	if len(reg.Warnings) != 1 || !strings.Contains(reg.Warnings[0], "重复") {
		t.Fatalf("warnings = %v", reg.Warnings)
	}
}

func TestLoadFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "registry.md")
	if err := os.WriteFile(path, []byte(sampleDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if reg.Path != path || len(reg.Services) != 2 {
		t.Fatalf("unexpected registry: %+v", reg)
	}
	if _, err := Load(filepath.Join(dir, "missing.md")); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestFileSourceKeepsLastGood(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "registry.md")
	if err := os.WriteFile(path, []byte(sampleDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	src := NewFileSource(path)
	reg, warnings := src.Load()
	if len(reg.Services) != 2 || len(warnings) != 0 {
		t.Fatalf("first load: %d services, warnings %v", len(reg.Services), warnings)
	}

	if err := os.WriteFile(path, []byte("```yaml\nservices: [oops\n```\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, warnings = src.Load()
	if len(reg.Services) != 2 {
		t.Fatalf("fallback failed, services = %d", len(reg.Services))
	}
	if len(warnings) == 0 {
		t.Fatal("expected a warning about the bad registry")
	}
}

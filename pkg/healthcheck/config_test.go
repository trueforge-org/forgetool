package healthcheck

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseStrictAndLenient(t *testing.T) {
	doc := []byte("http:\n  - port: \"8080\"\n    path: /health\nrunners:\n  - entrypoint: ignored\n")

	cfg, err := Parse(doc, true)
	if err == nil {
		t.Fatalf("strict parse should error on unknown key runners, got no error")
	}
	if !strings.Contains(err.Error(), "runners") {
		t.Fatalf("expected error mentioning runners, got %v", err)
	}

	cfg, err = Parse(doc, false)
	if err != nil {
		t.Fatalf("lenient parse should ignore runners: %v", err)
	}
	if len(cfg.HTTP) != 1 || cfg.HTTP[0].Port != "8080" || cfg.HTTP[0].Path != "/health" {
		t.Fatalf("unexpected lenient config: %+v", cfg)
	}
}

func TestParseEmptyDocument(t *testing.T) {
	cfg, err := Parse([]byte{}, true)
	if err != nil {
		t.Fatalf("expected no error for empty document, got %v", err)
	}
	if cfg.CheckCount() != 0 || cfg.HasProbes() {
		t.Fatalf("expected empty config, got %+v", cfg)
	}
}

func TestValidateErrors(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		want string
	}{
		{
			name: "bad http port",
			cfg:  Config{HTTP: []HTTPCheck{{Port: "notaport"}}},
			want: "http[0].port",
		},
		{
			name: "http port out of range",
			cfg:  Config{HTTP: []HTTPCheck{{Port: "70000"}}},
			want: "http[0].port",
		},
		{
			name: "empty http port",
			cfg:  Config{HTTP: []HTTPCheck{{Port: ""}}},
			want: "http[0].port",
		},
		{
			name: "path without slash",
			cfg:  Config{HTTP: []HTTPCheck{{Port: "8080", Path: "health"}}},
			want: "http[0].path",
		},
		{
			name: "statusCode out of range low",
			cfg:  Config{HTTP: []HTTPCheck{{Port: "8080", StatusCode: 99}}},
			want: "http[0].statusCode",
		},
		{
			name: "statusCode out of range high",
			cfg:  Config{HTTP: []HTTPCheck{{Port: "8080", StatusCode: 600}}},
			want: "http[0].statusCode",
		},
		{
			name: "bad tcp port",
			cfg:  Config{TCP: []TCPCheck{{Port: "abc"}}},
			want: "tcp[0].port",
		},
		{
			name: "empty command",
			cfg:  Config{HealthCommands: []CommandCheck{{Command: "   "}}},
			want: "healthCommands[0].command",
		},
		{
			name: "empty filePaths entry",
			cfg:  Config{FilePaths: []string{"", "  "}},
			want: "filePaths[0]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if err == nil {
				t.Fatalf("expected validation error %q, got none", tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("expected error containing %q, got %v", tt.want, err)
			}
		})
	}
}

func TestHTTPCheckEffectivePath(t *testing.T) {
	tests := []struct {
		h    HTTPCheck
		want string
	}{
		{HTTPCheck{}, "/"},
		{HTTPCheck{Path: ""}, "/"},
		{HTTPCheck{Path: "   "}, "/"},
		{HTTPCheck{Path: "/health"}, "/health"},
		{HTTPCheck{Path: "/healthz?x=1"}, "/healthz?x=1"},
	}

	for _, tt := range tests {
		if got := tt.h.EffectivePath(); got != tt.want {
			t.Errorf("EffectivePath() = %q, want %q", got, tt.want)
		}
	}
}

func TestHTTPCheckStatusOK(t *testing.T) {
	// no explicit statusCode: every 2xx and 3xx is healthy.
	h := HTTPCheck{Port: "8080"}
	for _, ok := range []int{200, 204, 301, 302, 399} {
		if !h.StatusOK(ok) {
			t.Errorf("StatusOK(%d) should be true without explicit statusCode", ok)
		}
	}
	for _, bad := range []int{199, 400, 500} {
		if h.StatusOK(bad) {
			t.Errorf("StatusOK(%d) should be false without explicit statusCode", bad)
		}
	}

	// explicit statusCode accepts only that status.
	exact := HTTPCheck{Port: "8080", StatusCode: 404}
	for _, ok := range []int{200, 204, 403, 500} {
		if ok == 404 {
			continue
		}
		if exact.StatusOK(ok) {
			t.Errorf("exact StatusOK(%d) should be false", ok)
		}
	}
	if !exact.StatusOK(404) {
		t.Errorf("exact StatusOK(404) should be true")
	}
}

func TestCommandCheckExpectedExitCodeOrDefault(t *testing.T) {
	var c3 = intPtr(3)
	tests := []struct {
		c    CommandCheck
		want int
	}{
		{CommandCheck{}, 0},
		{CommandCheck{ExpectedExitCode: nil}, 0},
		{CommandCheck{ExpectedExitCode: c3}, 3},
	}
	for _, tt := range tests {
		if got := tt.c.ExpectedExitCodeOrDefault(); got != tt.want {
			t.Errorf("ExpectedExitCodeOrDefault() = %d, want %d", got, tt.want)
		}
	}
}

func TestConfigHasProbesAndCheckCount(t *testing.T) {
	filePathsOnly := Config{FilePaths: []string{"/tmp/foo"}}
	if filePathsOnly.HasProbes() || filePathsOnly.CheckCount() != 0 {
		t.Fatalf("filePaths must not count as probes: %+v", filePathsOnly)
	}

	empty := Config{}
	if empty.HasProbes() || empty.CheckCount() != 0 {
		t.Fatalf("empty config should have no probes: %+v", empty)
	}

	httpOnly := Config{HTTP: []HTTPCheck{{Port: "80"}}}
	if !httpOnly.HasProbes() || httpOnly.CheckCount() != 1 {
		t.Fatalf("expected one http probe: %+v", httpOnly)
	}

	mixed := Config{
		HTTP:           []HTTPCheck{{Port: "80"}, {Port: "443"}},
		TCP:            []TCPCheck{{Port: "5432"}},
		HealthCommands: []CommandCheck{{Command: "true"}},
		FilePaths:      []string{"/tmp/foo"},
	}
	if !mixed.HasProbes() || mixed.CheckCount() != 4 {
		t.Fatalf("expected 4 probes (filePaths excluded), got %d", mixed.CheckCount())
	}
}

func TestParseUnknownKeyStrict(t *testing.T) {
	doc := []byte("http:\n  - port: \"8080\"\nunknownFoo: bar\n")
	if _, err := Parse(doc, true); err == nil {
		t.Fatalf("expected error on unknown key unknownFoo in strict mode")
	}
	if _, err := Parse(doc, false); err != nil {
		t.Fatalf("lenient parse should ignore unknownFoo: %v", err)
	}
}

func TestLoadContainerTestYAMLLenientEvenStrict(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "container-test.yaml")
	content := "http:\n  - port: \"8080\"\nrunners:\n  - entrypoint: ignored\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	cfg, err := Load(path, true)
	if err != nil {
		t.Fatalf("Load with strict=true on container-test.yaml should be lenient: %v", err)
	}
	if len(cfg.HTTP) != 1 || cfg.HTTP[0].Port != "8080" {
		t.Fatalf("unexpected config: %+v", cfg)
	}

	// A healthchecks.yaml with strict=true still errors on runners.
	path2 := filepath.Join(dir, "healthchecks.yaml")
	content2 := "http:\n  - port: \"8080\"\nrunners:\n  - entrypoint: ignored\n"
	if err := os.WriteFile(path2, []byte(content2), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Load(path2, true); err == nil {
		t.Fatalf("Load with strict=true on healthchecks.yaml should error on runners")
	}
	if _, err := Load(path2, false); err != nil {
		t.Fatalf("lenient Load on healthchecks.yaml should ignore runners: %v", err)
	}
}

func TestLoadMissingFile(t *testing.T) {
	var err error
	if _, err = Load("/does-not-exist/healthchecks.yaml", false); err == nil {
		t.Fatalf("expected error for missing file")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist, got %v", err)
	}
}

func intPtr(value int) *int {
	return &value
}

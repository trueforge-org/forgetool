package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func TestRunValidate(t *testing.T) {
	dir := t.TempDir()
	path := writeConfig(t, dir, "healthchecks.yaml", "http:\n  - port: \"8080\"\n  - port: \"9090\"\n")

	var out bytes.Buffer
	code := run([]string{"--validate", path}, &out, new(bytes.Buffer), func(string) string { return "" })
	if code != 0 {
		t.Fatalf("validate should return 0, got %d", code)
	}
	if !strings.Contains(out.String(), "checks=2") {
		t.Fatalf("expected checks=2 in output, got %q", out.String())
	}

	// no-probe case.
	path2 := writeConfig(t, dir, "healthchecks2.yaml", "tcp: []\n")
	out.Reset()
	code = run([]string{"--validate", path2}, &out, new(bytes.Buffer), func(string) string { return "" })
	if code != 0 {
		t.Fatalf("validate no-probe should return 0, got %d", code)
	}
	if !strings.Contains(out.String(), "no-probe") {
		t.Fatalf("expected no-probe in output, got %q", out.String())
	}
}

func TestRunValidateBadConfig(t *testing.T) {
	dir := t.TempDir()
	path := writeConfig(t, dir, "healthchecks.yaml", "http:\n  - port: \"notaport\"\n")

	var out bytes.Buffer
	code := run([]string{"--validate", path}, &out, new(bytes.Buffer), func(string) string { return "" })
	if code != 1 {
		t.Fatalf("bad config should return 1, got %d", code)
	}
}

func TestRunMissingFile(t *testing.T) {
	var out bytes.Buffer
	code := run([]string{"--validate", "/does-not-exist/healthchecks.yaml"}, &out, new(bytes.Buffer), func(string) string { return "" })
	if code != 1 {
		t.Fatalf("missing explicit file should return 1, got %d", code)
	}

	// HEALTHCHECK_CONFIG pointing at nonexistent path.
	code = run([]string{}, &out, new(bytes.Buffer), func(k string) string {
		if k == "HEALTHCHECK_CONFIG" {
			return "/does-not-exist/healthchecks.yaml"
		}
		return ""
	})
	if code != 1 {
		t.Fatalf("missing HEALTHCHECK_CONFIG file should return 1, got %d", code)
	}
}

func TestRunHTTPProbeSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	dir := t.TempDir()
	path := writeConfig(t, dir, "healthchecks.yaml", "http:\n  - port: \""+port+"\"\n    path: /\n")

	code := run([]string{path}, io.Discard, io.Discard, func(string) string { return "" })
	if code != 0 {
		t.Fatalf("http probe against 200 server should return 0, got %d", code)
	}
}

func TestRunHTTPProbeClosedPort(t *testing.T) {
	dir := t.TempDir()
	path := writeConfig(t, dir, "healthchecks.yaml", "http:\n  - port: \"1\"\n")

	code := run([]string{path}, io.Discard, io.Discard, func(string) string { return "" })
	if code != 1 {
		t.Fatalf("http probe against closed port should return 1, got %d", code)
	}
}

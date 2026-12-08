package chartFile

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// TestMain keeps UpdateChartFile tests off the network.
func TestMain(m *testing.M) {
	updateValuesSchemaFunc = func(*HelmChart, string) error { return nil }
	os.Exit(m.Run())
}

func setupSchemaServer(t *testing.T, status int, body string) *int32 {
	t.Helper()
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	origURL := commonSchemaURL
	commonSchemaURL = func(v string) string { return srv.URL + "/" + v + ".schema.json" }
	schemaCacheMu.Lock()
	schemaCache = map[string][]byte{}
	schemaCacheMu.Unlock()
	t.Cleanup(func() {
		srv.Close()
		commonSchemaURL = origURL
	})
	return &hits
}

func chartWithCommon(version string) *HelmChart {
	c := NewHelmChart()
	c.Metadata.Name = "demo"
	if version != "" {
		c.Metadata.Dependencies = []Dependency{{Name: "common", Version: version}}
	}
	return c
}

func writeStub(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "values.schema.json"), []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, filepath.Join(dir, "Chart.yaml")
}

func readSchema(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "values.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUpdateValuesSchema_Writes(t *testing.T) {
	setupSchemaServer(t, http.StatusOK, `{"type":"object"}`)
	dir, chartPath := writeStub(t)
	if err := updateValuesSchema(chartWithCommon("1.2.3"), chartPath); err != nil {
		t.Fatal(err)
	}
	if got := readSchema(t, dir); got != `{"type":"object"}` {
		t.Fatalf("unexpected schema: %s", got)
	}
}

func TestUpdateValuesSchema_NoCommon(t *testing.T) {
	hits := setupSchemaServer(t, http.StatusOK, `{}`)
	dir, chartPath := writeStub(t)
	if err := updateValuesSchema(chartWithCommon(""), chartPath); err != nil {
		t.Fatal(err)
	}
	if readSchema(t, dir) != "stub" || *hits != 0 {
		t.Fatal("expected file untouched and no request")
	}
}

func TestUpdateValuesSchema_NotFound(t *testing.T) {
	setupSchemaServer(t, http.StatusNotFound, "nope")
	dir, chartPath := writeStub(t)
	if err := updateValuesSchema(chartWithCommon("9.9.9"), chartPath); err != nil {
		t.Fatal(err)
	}
	if readSchema(t, dir) != "stub" {
		t.Fatal("expected file untouched")
	}
}

func TestUpdateValuesSchema_Errors(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"server error": {http.StatusInternalServerError, "boom"},
		"invalid json": {http.StatusOK, "not json"},
	} {
		t.Run(name, func(t *testing.T) {
			setupSchemaServer(t, tc.status, tc.body)
			dir, chartPath := writeStub(t)
			if err := updateValuesSchema(chartWithCommon("1.0.0"), chartPath); err == nil {
				t.Fatal("expected error")
			}
			if readSchema(t, dir) != "stub" {
				t.Fatal("expected file untouched")
			}
		})
	}
}

func TestUpdateValuesSchema_RetriesTransient(t *testing.T) {
	origDelay := schemaRetryDelay
	schemaRetryDelay = time.Millisecond
	t.Cleanup(func() { schemaRetryDelay = origDelay })

	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if atomic.AddInt32(&hits, 1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	origURL := commonSchemaURL
	commonSchemaURL = func(v string) string { return srv.URL + "/" + v }
	schemaCacheMu.Lock()
	schemaCache = map[string][]byte{}
	schemaCacheMu.Unlock()
	t.Cleanup(func() { srv.Close(); commonSchemaURL = origURL })

	dir, chartPath := writeStub(t)
	if err := updateValuesSchema(chartWithCommon("1.0.0"), chartPath); err != nil {
		t.Fatal(err)
	}
	if hits != 3 || readSchema(t, dir) != `{"ok":true}` {
		t.Fatalf("hits=%d schema=%s", hits, readSchema(t, dir))
	}
}

func TestUpdateValuesSchema_Cache(t *testing.T) {
	hits := setupSchemaServer(t, http.StatusOK, `{}`)
	_, chartPath := writeStub(t)
	for i := 0; i < 2; i++ {
		if err := updateValuesSchema(chartWithCommon("1.0.0"), chartPath); err != nil {
			t.Fatal(err)
		}
	}
	if *hits != 1 {
		t.Fatalf("expected 1 request, got %d", *hits)
	}
}

package chartFile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

const commonSchemaURLTemplate = "https://raw.githubusercontent.com/trueforge-org/websites/refs/heads/main/truecharts/public/schemas/common/%s.schema.json"

// schemaHTTPClient is package-level so tests can swap it.
var schemaHTTPClient = &http.Client{Timeout: 30 * time.Second}

// commonSchemaURL returns the download URL of the common schema for a version.
var commonSchemaURL = func(version string) string {
	return fmt.Sprintf(commonSchemaURLTemplate, version)
}

var updateValuesSchemaFunc = updateValuesSchema

var (
	schemaCache   = map[string][]byte{}
	schemaCacheMu sync.Mutex
)

// errSchemaNotFound is returned when the schema for a version is not published.
var errSchemaNotFound = errors.New("common schema not found")

// commonVersion returns the version of the "common" dependency, or "" if absent.
func commonVersion(chart *HelmChart) string {
	for _, dep := range chart.Metadata.Dependencies {
		if dep.Name == "common" {
			return dep.Version
		}
	}
	return ""
}

func fetchCommonSchema(version string) ([]byte, error) {
	schemaCacheMu.Lock()
	defer schemaCacheMu.Unlock()

	if body, ok := schemaCache[version]; ok {
		return body, nil
	}

	url := commonSchemaURL(version)
	resp, err := schemaHTTPClient.Get(url)
	if err != nil {
		return nil, fmt.Errorf("fetch common schema %s: %w", version, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: version %s (%s)", errSchemaNotFound, version, url)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch common schema %s: http %d for %s", version, resp.StatusCode, url)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read common schema %s: %w", version, err)
	}
	if !json.Valid(body) {
		return nil, fmt.Errorf("common schema %s from %s is not valid JSON", version, url)
	}

	schemaCache[version] = body
	return body, nil
}

// updateValuesSchema replaces the chart's values.schema.json with the common
// schema matching the chart's common dependency version.
func updateValuesSchema(chart *HelmChart, chartPath string) error {
	version := commonVersion(chart)
	if version == "" {
		log.Debug().Msgf("No common dependency in [%s], skipping values.schema.json", chart.Metadata.Name)
		return nil
	}

	body, err := fetchCommonSchema(version)
	if err != nil {
		if errors.Is(err, errSchemaNotFound) {
			log.Warn().Err(err).Msg("keeping existing values.schema.json")
			return nil
		}
		return err
	}

	return os.WriteFile(filepath.Join(filepath.Dir(chartPath), "values.schema.json"), body, 0o644)
}

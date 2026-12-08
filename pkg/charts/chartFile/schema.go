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

const schemaFetchAttempts = 3

// schemaRetryDelay is the base backoff between attempts; a var so tests can shrink it.
var schemaRetryDelay = 2 * time.Second

// fetchSchemaOnce performs a single GET. The bool reports whether the failure
// is transient (network error, 5xx, 429, truncated body) and worth retrying.
func fetchSchemaOnce(version, url string) ([]byte, bool, error) {
	resp, err := schemaHTTPClient.Get(url)
	if err != nil {
		return nil, true, fmt.Errorf("fetch common schema %s: %w", version, err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, false, fmt.Errorf("%w: version %s (%s)", errSchemaNotFound, version, url)
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return nil, true, fmt.Errorf("fetch common schema %s: http %d for %s", version, resp.StatusCode, url)
	case resp.StatusCode != http.StatusOK:
		return nil, false, fmt.Errorf("fetch common schema %s: http %d for %s", version, resp.StatusCode, url)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, true, fmt.Errorf("read common schema %s: %w", version, err)
	}
	return body, false, nil
}

func fetchCommonSchema(version string) ([]byte, error) {
	schemaCacheMu.Lock()
	defer schemaCacheMu.Unlock()

	if body, ok := schemaCache[version]; ok {
		return body, nil
	}

	url := commonSchemaURL(version)
	var body []byte
	var err error
	for attempt := 1; attempt <= schemaFetchAttempts; attempt++ {
		var retry bool
		body, retry, err = fetchSchemaOnce(version, url)
		if err == nil || !retry || attempt == schemaFetchAttempts {
			break
		}
		log.Warn().Err(err).Msgf("retrying common schema fetch (attempt %d/%d)", attempt, schemaFetchAttempts)
		time.Sleep(schemaRetryDelay * time.Duration(attempt))
	}
	if err != nil {
		return nil, err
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

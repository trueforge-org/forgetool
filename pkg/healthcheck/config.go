// Package healthcheck holds the healthchecks.yaml model and the probes that
// run from it. It is shared by the in-container forge-healthcheck binary and
// by the forgetool container test runner, so both agree on what "healthy"
// means.
package healthcheck

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Default config locations inside a container. LegacyConfigPath is read when
// the image still ships the pre-rename container-test.yaml.
const (
	DefaultConfigPath = "/healthchecks.yaml"
	LegacyConfigPath  = "/container-test.yaml"
)

// Config is the probe part of healthchecks.yaml.
//
// Test-only settings (runners, timeouts, mounts, ...) are not part of this
// file; they live in the compose files under ci/.
type Config struct {
	HTTP           []HTTPCheck    `yaml:"http"`
	TCP            []TCPCheck     `yaml:"tcp"`
	HealthCommands []CommandCheck `yaml:"healthCommands"`
	FilePaths      []string       `yaml:"filePaths"`
}

// HTTPCheck is a single HTTP readiness probe against 127.0.0.1.
type HTTPCheck struct {
	// Port is the container port, as a string for compatibility with the
	// existing quoted-port style ('8123').
	Port string `yaml:"port"`
	// Path defaults to "/".
	Path string `yaml:"path"`
	// StatusCode is the exact expected status. When 0, any 2xx or 3xx
	// response is healthy (see StatusOK).
	StatusCode int `yaml:"statusCode"`
}

// TCPCheck is a single TCP listen probe against 127.0.0.1.
type TCPCheck struct {
	Port string `yaml:"port"`
}

// CommandCheck is an exec-based probe, run as `sh -c <command>`.
type CommandCheck struct {
	Command string `yaml:"command"`
	// ExpectedExitCode defaults to 0 when nil.
	ExpectedExitCode *int `yaml:"expectedExitCode"`
	// ExpectedContent must be a substring of the output when MatchContent is true.
	ExpectedContent string `yaml:"expectedContent"`
	MatchContent    bool   `yaml:"matchContent"`
}

// DefaultHTTPPath is used when an HTTPCheck has no path.
const DefaultHTTPPath = "/"

// EffectivePath returns the request path, applying the default.
func (h HTTPCheck) EffectivePath() string {
	if strings.TrimSpace(h.Path) == "" {
		return DefaultHTTPPath
	}
	return h.Path
}

// StatusOK reports whether a response status is healthy for this check.
// With no explicit statusCode every 2xx and 3xx status is healthy; with one
// only that exact status is.
func (h HTTPCheck) StatusOK(status int) bool {
	if h.StatusCode != 0 {
		return status == h.StatusCode
	}
	return status >= 200 && status < 400
}

// ExpectedExitCodeOrDefault returns the expected exit code (0 when unset).
func (c CommandCheck) ExpectedExitCodeOrDefault() int {
	if c.ExpectedExitCode == nil {
		return 0
	}
	return *c.ExpectedExitCode
}

// HasProbes reports whether any in-container probe (http, tcp or
// healthCommands) is configured. filePaths are start-up waits for tests and
// are not part of the in-container probe.
func (c Config) HasProbes() bool {
	return len(c.HTTP) > 0 || len(c.TCP) > 0 || len(c.HealthCommands) > 0
}

// CheckCount returns the number of in-container probes.
func (c Config) CheckCount() int {
	return len(c.HTTP) + len(c.TCP) + len(c.HealthCommands)
}

// Parse decodes a healthchecks.yaml document. With strict set, unknown keys
// are an error; use it for healthchecks.yaml, and leave it off when reading a
// legacy container-test.yaml that still carries test-only keys.
func Parse(data []byte, strict bool) (Config, error) {
	var cfg Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(strict)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Load reads and parses a config file. A file named container-test.yaml is
// always parsed leniently, because it still carries test-only keys.
func Load(path string, strict bool) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	if strings.HasSuffix(path, "container-test.yaml") {
		strict = false
	}
	cfg, err := Parse(data, strict)
	if err != nil {
		return Config{}, fmt.Errorf("parse %s: %w", path, err)
	}
	return cfg, nil
}

// Validate checks the structure of the config.
func (c Config) Validate() error {
	for i, h := range c.HTTP {
		if err := validPort(h.Port); err != nil {
			return fmt.Errorf("http[%d].port: %w", i, err)
		}
		if p := strings.TrimSpace(h.Path); p != "" && !strings.HasPrefix(p, "/") {
			return fmt.Errorf("http[%d].path must start with '/', got %q", i, h.Path)
		}
		if h.StatusCode != 0 && (h.StatusCode < 100 || h.StatusCode > 599) {
			return fmt.Errorf("http[%d].statusCode %d is not a valid HTTP status", i, h.StatusCode)
		}
	}
	for i, t := range c.TCP {
		if err := validPort(t.Port); err != nil {
			return fmt.Errorf("tcp[%d].port: %w", i, err)
		}
	}
	for i, cmd := range c.HealthCommands {
		if strings.TrimSpace(cmd.Command) == "" {
			return fmt.Errorf("healthCommands[%d].command must not be empty", i)
		}
	}
	for i, p := range c.FilePaths {
		if strings.TrimSpace(p) == "" {
			return fmt.Errorf("filePaths[%d] must not be empty", i)
		}
	}
	return nil
}

func validPort(p string) error {
	p = strings.TrimSpace(p)
	if p == "" {
		return errors.New("must not be empty")
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("%q is not a port number between 1 and 65535", p)
	}
	return nil
}

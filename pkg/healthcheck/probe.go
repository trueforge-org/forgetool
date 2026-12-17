package healthcheck

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	tcpTimeout  = 5 * time.Second
	httpConnect = 5 * time.Second
	httpTotal   = 10 * time.Second
	// maxBody bounds how much of an HTTP body is drained before closing.
	maxBody = 64 << 10
)

// PortOverrideEnv returns the name of the environment variable that redirects
// a probed port, for apps whose listen port is changed through the
// environment: HEALTHCHECK_PORT_<configured port>=<actual port>.
func PortOverrideEnv(port string) string {
	return "HEALTHCHECK_PORT_" + strings.TrimSpace(port)
}

// ResolvePort applies the HEALTHCHECK_PORT_<port> override using getenv.
func ResolvePort(port string, getenv func(string) string) (string, error) {
	port = strings.TrimSpace(port)
	if getenv == nil {
		return port, nil
	}
	if _, err := strconv.Atoi(port); err != nil {
		return port, nil
	}
	name := PortOverrideEnv(port)
	override := strings.TrimSpace(getenv(name))
	if override == "" {
		return port, nil
	}
	n, err := strconv.Atoi(override)
	if err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("%s must be a port number, got %q", name, override)
	}
	return override, nil
}

// Prober runs checks from inside the container. The zero value is ready to
// use and probes 127.0.0.1 with the process environment.
type Prober struct {
	// Host defaults to 127.0.0.1.
	Host string
	// Getenv defaults to os.Getenv.
	Getenv func(string) string
	// Shell runs a command line; defaults to `sh -c`.
	Shell func(ctx context.Context, command string) (output string, exitCode int, err error)
}

func (p Prober) host() string {
	if p.Host == "" {
		return "127.0.0.1"
	}
	return p.Host
}

func (p Prober) getenv() func(string) string {
	if p.Getenv == nil {
		return os.Getenv
	}
	return p.Getenv
}

// CheckTCP verifies that the port accepts a connection.
func (p Prober) CheckTCP(ctx context.Context, c TCPCheck) error {
	port, err := ResolvePort(c.Port, p.getenv())
	if err != nil {
		return err
	}
	d := net.Dialer{Timeout: tcpTimeout}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(p.host(), port))
	if err != nil {
		return fmt.Errorf("tcp %s: %w", port, err)
	}
	return conn.Close()
}

// CheckHTTP performs a GET without following redirects, so a redirect
// response counts as the status it is.
func (p Prober) CheckHTTP(ctx context.Context, c HTTPCheck) error {
	port, err := ResolvePort(c.Port, p.getenv())
	if err != nil {
		return err
	}
	url := "http://" + net.JoinHostPort(p.host(), port) + c.EffectivePath()
	client := &http.Client{
		Timeout: httpTotal,
		Transport: &http.Transport{
			DialContext: (&net.Dialer{Timeout: httpConnect}).DialContext,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("http GET %s: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))

	if !c.StatusOK(resp.StatusCode) {
		want := "2xx/3xx"
		if c.StatusCode != 0 {
			want = strconv.Itoa(c.StatusCode)
		}
		return fmt.Errorf("http GET %s: status %d, expected %s", url, resp.StatusCode, want)
	}
	return nil
}

// CheckCommand runs the command through `sh -c` and verifies exit code and
// optional output content.
func (p Prober) CheckCommand(ctx context.Context, c CommandCheck) error {
	shell := p.Shell
	if shell == nil {
		shell = runShell
	}
	out, code, err := shell(ctx, c.Command)
	if err != nil {
		return fmt.Errorf("command %q: %w", c.Command, err)
	}
	if want := c.ExpectedExitCodeOrDefault(); code != want {
		return fmt.Errorf("command %q: exit code %d, expected %d", c.Command, code, want)
	}
	if c.MatchContent && !strings.Contains(out, c.ExpectedContent) {
		return fmt.Errorf("command %q: output does not contain %q", c.Command, c.ExpectedContent)
	}
	return nil
}

func runShell(ctx context.Context, command string) (string, int, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return string(out), 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return string(out), exitErr.ExitCode(), nil
	}
	return string(out), -1, err
}

// Run executes every configured probe, in order: tcp, http, healthCommands.
// It stops at the first failure. When no probe is configured it falls back to
// ProcessAlive, so an image without probes still reports a dead main process.
func (p Prober) Run(ctx context.Context, cfg Config) error {
	if !cfg.HasProbes() {
		if err := ProcessAlive("/proc"); err != nil {
			return fmt.Errorf("no probe configured and the main process is not running: %w", err)
		}
		return nil
	}
	for _, c := range cfg.TCP {
		if err := p.CheckTCP(ctx, c); err != nil {
			return err
		}
	}
	for _, c := range cfg.HTTP {
		if err := p.CheckHTTP(ctx, c); err != nil {
			return err
		}
	}
	for _, c := range cfg.HealthCommands {
		if err := p.CheckCommand(ctx, c); err != nil {
			return err
		}
	}
	return nil
}

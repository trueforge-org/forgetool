package healthcheck

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestResolvePort(t *testing.T) {
	tests := []struct {
		name    string
		port    string
		getenv  func(string) string
		want    string
		wantErr bool
	}{
		{"nil getenv", "8080", nil, "8080", false},
		{"no override", "8080", func(string) string { return "" }, "8080", false},
		{"valid override", "8080", func(k string) string {
			if k == "HEALTHCHECK_PORT_8080" {
				return "9090"
			}
			return ""
		}, "9090", false},
		{"override out of range", "8080", func(k string) string {
			if k == "HEALTHCHECK_PORT_8080" {
				return "70000"
			}
			return ""
		}, "", true},
		{"override not numeric", "8080", func(k string) string {
			if k == "HEALTHCHECK_PORT_8080" {
				return "notaport"
			}
			return ""
		}, "", true},
		{"non-numeric port passed through", "http", func(k string) string { return "" }, "http", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolvePort(tt.port, tt.getenv)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("ResolvePort(%q) = %q, want %q", tt.port, got, tt.want)
			}
		})
	}
}

func TestCheckTCP(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)

	p := Prober{Host: "127.0.0.1"}
	if err := p.CheckTCP(context.Background(), TCPCheck{Port: port}); err != nil {
		t.Fatalf("CheckTCP against listening port should succeed: %v", err)
	}

	closed := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port + 1)
	if err := p.CheckTCP(context.Background(), TCPCheck{Port: closed}); err == nil {
		t.Fatalf("CheckTCP against closed port should fail")
	}
}

func TestCheckTCPPortOverride(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()
	actual := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)

	p := Prober{
		Host: "127.0.0.1",
		Getenv: func(k string) string {
			if k == "HEALTHCHECK_PORT_8080" {
				return actual
			}
			return ""
		},
	}
	if err := p.CheckTCP(context.Background(), TCPCheck{Port: "8080"}); err != nil {
		t.Fatalf("CheckTCP with port override should succeed: %v", err)
	}
}

func TestCheckHTTP(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	defer okSrv.Close()
	okPort := strings.TrimPrefix(okSrv.URL, "http://127.0.0.1:")

	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	defer redirectSrv.Close()
	redirectPort := strings.TrimPrefix(redirectSrv.URL, "http://127.0.0.1:")

	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	}))
	defer errSrv.Close()
	errPort := strings.TrimPrefix(errSrv.URL, "http://127.0.0.1:")

	p := Prober{Host: "127.0.0.1"}

	// 200 ok.
	if err := p.CheckHTTP(context.Background(), HTTPCheck{Port: okPort, Path: "/"}); err != nil {
		t.Fatalf("200 should be ok: %v", err)
	}

	// 302 without explicit statusCode: no redirect following, so 3xx is healthy.
	if err := p.CheckHTTP(context.Background(), HTTPCheck{Port: redirectPort, Path: "/"}); err != nil {
		t.Fatalf("302 should be ok without explicit statusCode: %v", err)
	}

	// 500 fails.
	if err := p.CheckHTTP(context.Background(), HTTPCheck{Port: errPort, Path: "/"}); err == nil {
		t.Fatalf("500 should fail")
	}

	// explicit statusCode 404 matches.
	if err := p.CheckHTTP(context.Background(), HTTPCheck{Port: redirectPort, Path: "/", StatusCode: 302}); err != nil {
		t.Fatalf("explicit 302 should match: %v", err)
	}

	// port override via Getenv.
	override := Prober{
		Host: "127.0.0.1",
		Getenv: func(k string) string {
			if k == "HEALTHCHECK_PORT_9999" {
				return okPort
			}
			return ""
		},
	}
	if err := override.CheckHTTP(context.Background(), HTTPCheck{Port: "9999", Path: "/"}); err != nil {
		t.Fatalf("CheckHTTP with port override should succeed: %v", err)
	}
}

func TestCheckHTTPEffectivePathDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	p := Prober{Host: "127.0.0.1"}
	if err := p.CheckHTTP(context.Background(), HTTPCheck{Port: port}); err != nil {
		t.Fatalf("default path / should work: %v", err)
	}
}

func TestCheckCommandShellHook(t *testing.T) {
	called := false
	shell := func(ctx context.Context, command string) (string, int, error) {
		called = true
		return "output", 0, nil
	}
	p := Prober{Shell: shell}
	if err := p.CheckCommand(context.Background(), CommandCheck{Command: "true"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !called {
		t.Fatalf("shell hook should be called")
	}

	// exit code mismatch.
	shell = func(ctx context.Context, command string) (string, int, error) {
		return "boom", 2, nil
	}
	p = Prober{Shell: shell}
	if err := p.CheckCommand(context.Background(), CommandCheck{Command: "false", ExpectedExitCode: intPtr(0)}); err == nil {
		t.Fatalf("exit code mismatch should fail")
	}

	// shell error.
	shell = func(ctx context.Context, command string) (string, int, error) {
		return "", -1, errors.New("shell broken")
	}
	p = Prober{Shell: shell}
	if err := p.CheckCommand(context.Background(), CommandCheck{Command: "whatever"}); err == nil {
		t.Fatalf("shell error should fail")
	}

	// content match.
	shell = func(ctx context.Context, command string) (string, int, error) {
		return "hello world", 0, nil
	}
	p = Prober{Shell: shell}
	if err := p.CheckCommand(context.Background(), CommandCheck{Command: "echo hi", ExpectedContent: "world", MatchContent: true}); err != nil {
		t.Fatalf("content match should pass: %v", err)
	}

	// content mismatch.
	shell = func(ctx context.Context, command string) (string, int, error) {
		return "hello world", 0, nil
	}
	p = Prober{Shell: shell}
	if err := p.CheckCommand(context.Background(), CommandCheck{Command: "echo hi", ExpectedContent: "nope", MatchContent: true}); err == nil {
		t.Fatalf("content mismatch should fail")
	}
}

func TestCheckCommandRealShell(t *testing.T) {
	p := Prober{} // defaults to sh -c
	if err := p.CheckCommand(context.Background(), CommandCheck{Command: "true"}); err != nil {
		t.Fatalf("true should pass: %v", err)
	}
	if err := p.CheckCommand(context.Background(), CommandCheck{Command: "exit 3", ExpectedExitCode: intPtr(3)}); err != nil {
		t.Fatalf("exit 3 with ExpectedExitCode 3 should pass: %v", err)
	}
}

func TestRunOrderAndNoProbeFallback(t *testing.T) {
	var order []string
	shell := func(ctx context.Context, command string) (string, int, error) {
		order = append(order, "cmd:"+command)
		return "", 0, nil
	}
	p := Prober{Shell: shell}

	ctx := context.Background()

	// Empty config falls back to ProcessAlive. On Linux PID 1 exists so this
	// succeeds; on other OSes just assert no panic / nil error.
	if runtime.GOOS == "linux" {
		if err := p.Run(ctx, Config{}); err != nil {
			t.Fatalf("Run with no probes should succeed (fallback): %v", err)
		}
	} else {
		t.Skip("ProcessAlive fallback only meaningful on Linux")
	}

	// With probes, order is tcp, http, healthCommands.
	order = nil
	cfg := Config{
		TCP:            []TCPCheck{{Port: "1"}},
		HTTP:           []HTTPCheck{{Port: "2", Path: "/"}},
		HealthCommands: []CommandCheck{{Command: "x"}},
	}
	// Use a shell that always succeeds; TCP will fail on port 1 but we still
	// want to see Run attempt tcp first. Just check it returns an error (tcp
	// fails) before reaching http/cmd.
	if err := p.Run(ctx, cfg); err == nil {
		t.Fatalf("expected Run to fail on tcp to closed port")
	}
	if len(order) > 0 {
		t.Fatalf("Run should stop at first tcp failure and not run shell, got %v", order)
	}

	// TCP succeeds only when there's a listener; then http runs; then cmd.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()
	tcpPort := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)

	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer httpSrv.Close()
	httpPort := strings.TrimPrefix(httpSrv.URL, "http://127.0.0.1:")

	order = nil
	cfg = Config{
		TCP:            []TCPCheck{{Port: tcpPort}},
		HTTP:           []HTTPCheck{{Port: httpPort, Path: "/"}},
		HealthCommands: []CommandCheck{{Command: "true"}},
	}
	if err := p.Run(ctx, cfg); err != nil {
		t.Fatalf("Run should succeed: %v", err)
	}
	if len(order) != 1 || order[0] != "cmd:true" {
		t.Fatalf("expected only the command to run after tcp/http pass, got %v", order)
	}
}

func TestProberDefaults(t *testing.T) {
	p := Prober{}
	if p.host() != "127.0.0.1" {
		t.Errorf("host() default = %q, want 127.0.0.1", p.host())
	}
	if p.getenv() == nil {
		t.Fatalf("getenv() default should not be nil")
	}
	if p.getenv()("HEALTHCHECK_PORT_80") != "" {
		t.Errorf("default getenv should return empty for unset var")
	}
}

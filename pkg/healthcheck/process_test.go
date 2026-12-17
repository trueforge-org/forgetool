package healthcheck

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// writeProcTree builds a fake /proc tree under root and returns it.
func writeProcTree(t *testing.T, root string, entries map[string]procEntry) {
	t.Helper()
	for name, e := range entries {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
		if e.stat != "" {
			if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(e.stat), 0o644); err != nil {
				t.Fatalf("write stat %s: %v", name, err)
			}
		}
		if e.comm != "" {
			if err := os.WriteFile(filepath.Join(dir, "comm"), []byte(e.comm), 0o644); err != nil {
				t.Fatalf("write comm %s: %v", name, err)
			}
		}
	}
}

type procEntry struct {
	stat string
	comm string
}

func TestProcessAliveZombie(t *testing.T) {
	root := t.TempDir()
	writeProcTree(t, root, map[string]procEntry{
		"1": {stat: "1 (init) Z 0 0 0 0 0", comm: "init\n"},
	})
	var err error
	if err = ProcessAlive(root); err == nil {
		t.Fatalf("expected zombie PID 1 to fail")
	}
	if !strings.Contains(err.Error(), "zombie") {
		t.Fatalf("expected zombie error, got %v", err)
	}
}

func TestProcessAliveNonInitReturnsNil(t *testing.T) {
	root := t.TempDir()
	writeProcTree(t, root, map[string]procEntry{
		"1": {stat: "1 (myapp) S 0 0 0 0 0", comm: "myapp\n"},
	})
	if err := ProcessAlive(root); err != nil {
		t.Fatalf("non-init PID 1 should return nil, got %v", err)
	}
}

func TestProcessAliveInitWithoutChild(t *testing.T) {
	root := t.TempDir()
	writeProcTree(t, root, map[string]procEntry{
		"1": {stat: "1 (tini) S 0 0 0 0 0", comm: "tini\n"},
	})
	var err error
	if err = ProcessAlive(root); err == nil {
		t.Fatalf("expected init without live child to fail")
	}
	if !strings.Contains(err.Error(), "no live child") {
		t.Fatalf("expected no-live-child error, got %v", err)
	}
}

func TestProcessAliveInitWithLiveChild(t *testing.T) {
	root := t.TempDir()
	writeProcTree(t, root, map[string]procEntry{
		"1":  {stat: "1 (tini) S 0 0 0 0 0", comm: "tini\n"},
		"42": {stat: "42 (app) S 1 0 0 0 0", comm: "app\n"},
	})
	if err := ProcessAlive(root); err != nil {
		t.Fatalf("init with live child should pass, got %v", err)
	}
}

func TestProcessAliveZombieOnlyChild(t *testing.T) {
	root := t.TempDir()
	writeProcTree(t, root, map[string]procEntry{
		"1":  {stat: "1 (tini) S 0 0 0 0 0", comm: "tini\n"},
		"42": {stat: "42 (zombie) Z 1 0 0 0 0", comm: "zombie\n"},
	})
	var err error
	if err = ProcessAlive(root); err == nil {
		t.Fatalf("expected zombie-only child to fail")
	}
	if !strings.Contains(err.Error(), "no live child") {
		t.Fatalf("expected no-live-child error, got %v", err)
	}
}

func TestProcessAliveSkipsSelf(t *testing.T) {
	root := t.TempDir()
	self := strconv.Itoa(os.Getpid())
	writeProcTree(t, root, map[string]procEntry{
		"1":  {stat: "1 (tini) S 0 0 0 0 0", comm: "tini\n"},
		self: {stat: self + " (self) S 1 0 0 0 0", comm: "self\n"},
	})
	if err := ProcessAlive(root); err == nil {
		t.Fatalf("expected init with no live child other than self to fail")
	}
}

func TestReadStatCommWithSpacesAndParens(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "42"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// Format: <pid> (<comm>) <state> <ppid> ...
	stat := "42 (a (b) c) S 1 42 42 0 0 -1 42 0 0 0 20 0 1 0 123 456 7 8 9 10 11 12 13 14 15 16 17 0 0 0"
	if err := os.WriteFile(filepath.Join(root, "42", "stat"), []byte(stat), 0o644); err != nil {
		t.Fatalf("write stat: %v", err)
	}
	state, ppid, err := readStat(filepath.Join(root, "42", "stat"))
	if err != nil {
		t.Fatalf("readStat: %v", err)
	}
	if state != 'S' {
		t.Fatalf("state = %c, want S", state)
	}
	if ppid != 1 {
		t.Fatalf("ppid = %d, want 1", ppid)
	}
}

func TestReadStatMalformed(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "1"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "1", "stat"), []byte("no parens here"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, _, err := readStat(filepath.Join(root, "1", "stat")); err == nil {
		t.Fatalf("expected malformed error")
	}
}

func TestReadStatMissingFile(t *testing.T) {
	if _, _, err := readStat(filepath.Join(t.TempDir(), "does-not-exist", "stat")); err == nil {
		t.Fatalf("expected error for missing stat file")
	}
}

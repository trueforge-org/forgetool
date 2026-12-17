package healthcheck

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// initNames are minimal init processes. They stay alive on their own, so a
// container whose PID 1 is one of them is only healthy while it still has a
// live child.
var initNames = map[string]bool{"tini": true, "dumb-init": true, "docker-init": true}

// ProcessAlive is the fallback probe for images that configure no probe: the
// main process (PID 1) must not be a zombie, and when PID 1 is an init it must
// have at least one live child. procRoot is "/proc" in a container.
func ProcessAlive(procRoot string) error {
	state, _, err := readStat(filepath.Join(procRoot, "1", "stat"))
	if err != nil {
		return err
	}
	if state == 'Z' {
		return errors.New("PID 1 is a zombie")
	}

	comm, err := os.ReadFile(filepath.Join(procRoot, "1", "comm"))
	if err != nil {
		return err
	}
	if !initNames[strings.TrimSpace(string(comm))] {
		return nil
	}

	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return err
	}
	self := strconv.Itoa(os.Getpid())
	for _, e := range entries {
		name := e.Name()
		if _, convErr := strconv.Atoi(name); convErr != nil || name == "1" || name == self {
			continue
		}
		st, ppid, statErr := readStat(filepath.Join(procRoot, name, "stat"))
		if statErr != nil {
			// The process may exit while we scan.
			continue
		}
		if ppid == 1 && st != 'Z' {
			return nil
		}
	}
	return errors.New("init has no live child process")
}

// readStat returns the state letter and parent PID from a /proc/<pid>/stat
// file. The command name is in parentheses and may itself contain spaces and
// parentheses, so parsing starts after the last ')'.
func readStat(path string) (state byte, ppid int, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, err
	}
	s := string(data)
	idx := strings.LastIndex(s, ")")
	if idx < 0 {
		return 0, 0, fmt.Errorf("malformed %s", path)
	}
	fields := strings.Fields(s[idx+1:])
	if len(fields) < 2 || len(fields[0]) == 0 {
		return 0, 0, fmt.Errorf("malformed %s", path)
	}
	ppid, err = strconv.Atoi(fields[1])
	if err != nil {
		return 0, 0, fmt.Errorf("malformed %s: %w", path, err)
	}
	return fields[0][0], ppid, nil
}

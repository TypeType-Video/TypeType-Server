package config

import (
	"os"
	"strconv"
	"strings"
)

const (
	minSessionBudget = 512 << 20
	maxSessionBudget = 2 << 30
)

// SessionBudget bounds the media all playbacks hold. Past it the server puts playbacks prepared for a click back to
// sleep and downloads them again at the click, so a server with room keeps more: a sixth of its container's limit, or a
// sixteenth of a machine it shares, between 512 MB and 2 GB.
func SessionBudget() int64 {
	if mb := IntEnv("SABR_SESSION_BYTE_BUDGET_MB", 0); mb > 0 {
		return int64(max(64, mb)) << 20
	}
	return sessionBudget(ContainerMemory(), machineMemory())
}

func sessionBudget(container, machine int64) int64 {
	room := machine / 16
	if container > 0 {
		room = container / 6
	}
	return min(max(room, minSessionBudget), maxSessionBudget)
}

// ContainerMemory is the memory limit of the container, 0 without one.
func ContainerMemory() int64 {
	b, err := os.ReadFile("/sys/fs/cgroup/memory.max")
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func machineMemory() int64 {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "MemTotal:" {
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			return kb << 10
		}
	}
	return 0
}

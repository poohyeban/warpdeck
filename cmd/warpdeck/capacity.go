package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// These counters are container-wide. Never present them as per-listener
// errors, or silently substitute zero when the kernel file is unavailable.
type capacity struct {
	Max      int               `json:"max_connections"`
	Backlog  int               `json:"requested_backlog"`
	Limit    *uint64           `json:"somaxconn,omitempty"`
	Counters map[string]uint64 `json:"counters"`
	Warnings []string          `json:"warnings,omitempty"`
}

func readCounter(path string) *uint64 {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

func listenCounters(raw string) map[string]uint64 {
	counters := map[string]uint64{}
	lines := strings.Split(raw, "\n")
	for i := 0; i+1 < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "TcpExt:") {
			continue
		}
		keys, vals := strings.Fields(lines[i]), strings.Fields(lines[i+1])
		if len(keys) != len(vals) || vals[0] != "TcpExt:" {
			continue
		}
		for j, k := range keys {
			if k == "ListenDrops" || k == "ListenOverflows" {
				if v, err := strconv.ParseUint(vals[j], 10, 64); err == nil {
					counters[k] = v
				}
			}
		}
		break
	}
	return counters
}

func proxyCapacity(s Socks, proc, cgroup string) capacity {
	c := capacity{Max: s.Max, Backlog: s.requestedBacklog(),
		Limit:    readCounter(filepath.Join(proc, "sys/net/core/somaxconn")),
		Counters: listenCounters(read(filepath.Join(proc, "net/netstat")))}
	for _, k := range []string{"pids.current", "pids.peak", "pids.max", "memory.current", "memory.peak", "memory.max", "memory.swap.current"} {
		if v := readCounter(filepath.Join(cgroup, k)); v != nil {
			c.Counters[k] = *v
		}
	}
	if c.Limit != nil && uint64(c.Backlog) > *c.Limit {
		c.Warnings = append(c.Warnings, fmt.Sprintf("requested backlog exceeds somaxconn (%d)", *c.Limit))
	}
	if n, ok := c.Counters["pids.max"]; ok && uint64(c.Max) >= n {
		c.Warnings = append(c.Warnings, "max_connections leaves no thread budget for WARP and supervision")
	}
	return c
}

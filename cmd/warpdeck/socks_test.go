package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFreshSocksDefaults(t *testing.T) {
	c, err := decode(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	if c.Socks.Max != 128 || c.Socks.Backlog != 128 || !strings.HasPrefix(render3proxy(c.Socks), "maxconn 128\nbacklog 128\n") {
		t.Fatal("unexpected fresh install capacity", c.Socks)
	}
}

func legacySocksConfig(t *testing.T) Config {
	t.Helper()
	current, err := decode(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	current.Socks.Max = 32
	current.Socks.Backlog = 0
	c, err := decode(canonical(current))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSocksCompatibility(t *testing.T) {
	c := legacySocksConfig(t)
	p := render3proxy(c.Socks)
	if c.Socks.requestedBacklog() != 5 || !strings.HasPrefix(p, "maxconn 32\ntimeouts 1 5 30 60 180 1800 15 60 15 5\nauth iponly\n") || !strings.HasSuffix(p, "socks -64 -i:: -p1080\n") {
		t.Fatal(p)
	}
	for _, k := range optionalSocksKeys {
		if bytes.Contains(canonical(c), []byte(fmt.Sprintf("%q:", k))) {
			t.Errorf("unexpected key %s in legacy output", k)
		}
	}
	other, err := setField(c, "socks.max_connections", "128")
	if err != nil || other.Socks.requestedBacklog() != 17 {
		t.Fatal(err, other)
	}
	// An unchanged configuration keeps the same revision on reload.
	other, err = setField(c, "socks.backlog", "0")
	if err != nil || digest(c) != digest(other) {
		t.Fatal(err, other)
	}
}

func TestSocksTuningRoundTrip(t *testing.T) {
	base := legacySocksConfig(t)
	c := base
	for _, op := range [][2]string{
		{"socks.max_connections", "128"}, {"socks.backlog", "128"}, {"socks.buffer_bytes", "32768"},
		{"socks.tcp_nodelay", "true"}, {"socks.tcp_keepalive", "true"},
		{"socks.timeouts.connect", "10"}, {"socks.timeouts.connection_long", "600"},
	} {
		next, err := setField(c, op[0], op[1])
		if err != nil || digest(next.Socks) == digest(c.Socks) {
			t.Fatalf("%s: %v", op[0], err)
		}
		c = next
	}
	again, e := decode(canonical(c))
	if e != nil || digest(c) != digest(again) {
		t.Fatal(e)
	}
	if c.Socks.requestedBacklog() != 128 || digest(c.Gateway) != digest(base.Gateway) || c.Egress != base.Egress {
		t.Fatal(c)
	}
	dir := t.TempDir()
	if err := render(c, dir); err != nil {
		t.Fatal(err)
	}
	p := read(filepath.Join(dir, "3proxy.cfg"))
	for _, text := range []string{
		"maxconn 128\nbacklog 128\ntimeouts 1 5 30 60 180 600 15 60 10 5\nauth iponly",
		"deny * 0.0.0.0/0,::ffff:0.0.0.0/96",
		"socks -64 -i:: -p1080 -b32768 -ocTCP_NODELAY,SO_KEEPALIVE -osTCP_NODELAY,SO_KEEPALIVE",
	} {
		if !strings.Contains(p, text) {
			t.Fatal(p)
		}
	}
	if !strings.Contains(read(filepath.Join(dir, "settings.env")), "PROXY_REVISION="+digest(c.Socks)) {
		t.Fatal("missing tuning revision")
	}
	reset, e := setField(c, "socks.timeouts", "{}")
	if e != nil || len(reset.Socks.Timeouts) > 0 {
		t.Fatal(e)
	}
}

func TestSocksTuningStrictInput(t *testing.T) {
	c, err := decode(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range [][2]string{
		{"socks.backlog", "-1"}, {"socks.backlog", "2147483648"}, {"socks.backlog", "null"},
		{"socks.backlog", "5.0"}, {"socks.Backlog", "20"}, {"socks.back_log", "1"},
		{"socks.buffer_bytes", "1"}, {"socks.buffer_bytes", "1048577"},
		{"socks.tcp_nodelay", "1"}, {"socks.tcp_keepalive", "null"},
		{"socks.timeouts", "null"}, {"socks.timeouts", "[]"}, {"socks.timeouts", "{\"dns\":1,\"dns\":3}"},
		{"socks.timeouts.nope", "2"}, {"socks.timeouts.connect", "0"}, {"socks.timeouts.dns", "2000001"},
		{"socks.timeouts.byte_long", "null"}, {"socks.timeouts.dns", "true"}, {"socks.timeouts.connect", "4e2"},
		{"socks.timeouts.connect", "1 2"}, {"socks.timeouts.dns", "\"12\\nallow *\""},
		{"socks.timeouts.", "12"}, {"socks.port.dns", "1"}, {"gateway.backlog", "128"},
	} {
		if _, err := setField(c, op[0], op[1]); err == nil {
			t.Errorf("accepted %v", op)
		}
	}
	for i, k := range timeoutFields {
		c, err = setField(c, "socks.timeouts."+k.name, fmt.Sprint(i+1))
		if err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(render3proxy(c.Socks), "timeouts 1 2 3 4 5 6 7 8 9 10\n") {
		t.Fatal("timeout order")
	}
}

func TestCapacityUsesKernelValues(t *testing.T) {
	dir := t.TempDir()
	write := func(path, data string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("sys/net/core/somaxconn", "64\n")
	write("net/netstat", "TcpExt: ListenDrops Extra ListenOverflows\nTcpExt: 23 0 19\n")
	write("pids.max", "96")
	write("memory.max", "max")
	cap := proxyCapacity(Socks{Max: 128, Backlog: 128}, dir, dir)
	if cap.Counters["ListenOverflows"] != 19 || cap.Counters["ListenDrops"] != 23 || len(cap.Warnings) != 2 {
		t.Fatal(cap)
	}
	if _, ok := cap.Counters["memory.max"]; ok {
		t.Fatal("unlimited != zero")
	}
	if len(listenCounters("TcpExt: ListenOverflows\nTcpExt:")) != 0 {
		t.Fatal("invalid input")
	}
}

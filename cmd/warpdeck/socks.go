package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"strings"
)

type Socks struct {
	Listen       string         `json:"listen"`
	Port         int            `json:"port"`
	Allowed      []string       `json:"allowed_sources"`
	Max          int            `json:"max_connections"`
	Resolution   string         `json:"resolution"`
	UDP          bool           `json:"udp"`
	Backlog      int            `json:"backlog,omitempty"`
	BufferBytes  int            `json:"buffer_bytes,omitempty"`
	TCPNoDelay   bool           `json:"tcp_nodelay,omitempty"`
	TCPKeepAlive bool           `json:"tcp_keepalive,omitempty"`
	Timeouts     map[string]int `json:"timeouts,omitempty"`
}

// Preserve the order required by the 3proxy timeouts directive. JSON keys
// are named so an operator can override one timeout without copying all ten.
var timeoutFields = [...]struct {
	name    string
	seconds int
}{
	{"byte_short", 1}, {"byte_long", 5}, {"string_short", 30}, {"string_long", 60},
	{"connection_short", 180}, {"connection_long", 1800}, {"dns", 15},
	{"chain", 60}, {"connect", 15}, {"connectback", 5},
}

var optionalSocksKeys = [...]string{"backlog", "buffer_bytes", "tcp_nodelay", "tcp_keepalive", "timeouts"}

func checkSocksKeys(m map[string]json.RawMessage, version int) error {
	required := []string{"listen", "port", "allowed_sources", "max_connections", "resolution", "udp"}
	if version == 2 {
		for _, k := range optionalSocksKeys {
			if _, present := m[k]; present {
				required = append(required, k)
			}
		}
	}
	return exactKeys(m, required...)
}

func (s Socks) validateTuning() error {
	if s.Max < 1 || s.Max > 2147483647 {
		return errors.New("socks.max_connections must be a positive 32-bit integer")
	}
	if s.Backlog < 0 || s.Backlog > 2147483647 {
		return errors.New("socks.backlog must be 0..2147483647 (0 uses the 3proxy default)")
	}
	if s.BufferBytes != 0 && (s.BufferBytes < 4096 || s.BufferBytes > 1048576) {
		return errors.New("socks.buffer_bytes must be 0 or 4096..1048576")
	}
	for k, n := range s.Timeouts {
		found := false
		for _, field := range timeoutFields {
			if k == field.name {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("unknown socks.timeouts field %q", k)
		}
		if n < 1 || n > 2000000 {
			return fmt.Errorf("socks.timeouts.%s must be 1..2000000 seconds", k)
		}
	}
	return nil
}

func (s Socks) requestedBacklog() int {
	if s.Backlog == 0 {
		return 1 + s.Max/8
	}
	return s.Backlog
}

// Keep absent tuning fields out of the saved configuration so unmodified
// v2 files retain their revision and can still be read by older releases.
func setField(c Config, path, value string) (Config, error) {
	var m map[string]any
	if err := json.Unmarshal(canonical(c), &m); err != nil {
		return c, err
	}
	raw := json.RawMessage(value)
	if !json.Valid(raw) {
		return c, errors.New("expected one JSON value")
	}
	// Validate before decoding the replacement into a map loses duplicate keys.
	if err := noDuplicates(json.NewDecoder(bytes.NewReader(raw))); err != nil {
		return c, err
	}
	parts := strings.Split(path, ".")
	if len(parts) == 3 && parts[0] == "socks" && parts[1] == "timeouts" {
		s := m["socks"].(map[string]any)
		if s["timeouts"] == nil {
			s["timeouts"] = map[string]any{}
		}
	}
	obj := m
	for _, p := range parts[:len(parts)-1] {
		next, ok := obj[p].(map[string]any)
		if !ok {
			return c, errors.New("unknown configuration path")
		}
		obj = next
	}
	// decode validates the full path, including optional fields that were
	// not present in an older file. Keep integer tokens unmodified.
	obj[parts[len(parts)-1]] = raw
	return decode(canonical(m))
}

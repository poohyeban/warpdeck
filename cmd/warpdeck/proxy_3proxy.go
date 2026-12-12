package main

import (
	"fmt"
	"net/netip"
	"strings"
)

// Render only validated fields. No raw proxy arguments or directives
// are accepted from configuration.
func render3proxy(s Socks) string {
	ops := "CONNECT"
	if s.UDP {
		ops += ",UDPASSOC"
	}
	family := "64"
	if s.Resolution == "prefer_ipv4" {
		family = "46"
	}
	proxy := fmt.Sprintf("maxconn %d\n", s.Max)
	if s.Backlog != 0 {
		proxy += fmt.Sprintf("backlog %d\n", s.Backlog)
	}
	proxy += "timeouts"
	for _, field := range timeoutFields {
		n, ok := s.Timeouts[field.name]
		if !ok {
			n = field.seconds
		}
		proxy += fmt.Sprintf(" %d", n)
	}
	proxy += "\nauth iponly\n"
	// Dual-stack sockets expose IPv4 clients as IPv4-mapped IPv6 addresses.
	// Match those against IPv4 ACLs first, then prevent ::/0 from implicitly
	// authorizing IPv4 clients which the IPv4 ACL did not allow.
	var allowed4, allowed6 []string
	for _, source := range s.Allowed {
		prefix, _ := netip.ParsePrefix(source)
		if prefix.Addr().Is4() {
			mapped := netip.AddrFrom16(prefix.Addr().As16())
			allowed4 = append(allowed4, source, netip.PrefixFrom(mapped, prefix.Bits()+96).String())
		} else {
			allowed6 = append(allowed6, source)
		}
	}
	if len(allowed4) > 0 {
		proxy += fmt.Sprintf("allow * %s * * %s\n", strings.Join(allowed4, ","), ops)
	}
	proxy += "deny * 0.0.0.0/0,::ffff:0.0.0.0/96\n"
	if len(allowed6) > 0 {
		proxy += fmt.Sprintf("allow * %s * * %s\n", strings.Join(allowed6, ","), ops)
	}
	var options []string
	if s.TCPNoDelay {
		options = append(options, "TCP_NODELAY")
	}
	if s.TCPKeepAlive {
		options = append(options, "SO_KEEPALIVE")
	}
	proxy += fmt.Sprintf("deny *\nsetgid 65534\nsetuid 65534\nsocks -%s -i%s -p%d", family, s.Listen, s.Port)
	if s.BufferBytes > 0 {
		proxy += fmt.Sprintf(" -b%d", s.BufferBytes)
	}
	if len(options) > 0 {
		opts := strings.Join(options, ",")
		proxy += " -oc" + opts + " -os" + opts
	}
	proxy += "\n"

	return proxy
}

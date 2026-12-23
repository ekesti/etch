package proxy

import (
	"net/netip"
	"testing"
)

// TestSYS17ParseCIDRRuleIPv4MappedIPv6 verifies SYS-17:
// IPv4-mapped IPv6 CIDRs like ::ffff:192.168.1.0/120 produce valid unmapped
// IPv4 prefixes instead of invalid prefixes whose Contains always returns false.
func TestSYS17ParseCIDRRuleIPv4MappedIPv6(t *testing.T) {
	tests := []struct {
		cidr    string
		match   string
		noMatch string
	}{
		{"::ffff:192.168.1.0/120", "192.168.1.42", "192.168.2.1"},
		{"::ffff:10.0.0.0/104", "10.20.30.40", "11.0.0.1"},
		{"::ffff:0:0/96", "1.2.3.4", ""},
		{"169.254/16", "169.254.10.20", "169.255.0.1"},
	}
	for _, tt := range tests {
		p, ok := parseCIDRRule(tt.cidr)
		if !ok || !p.IsValid() {
			t.Fatalf("parseCIDRRule(%q) = (%v, %v), want valid prefix", tt.cidr, p, ok)
		}
		if !p.Contains(netip.MustParseAddr(tt.match)) {
			t.Errorf("prefix %v from %q did not match %s", p, tt.cidr, tt.match)
		}
		if tt.noMatch != "" && p.Contains(netip.MustParseAddr(tt.noMatch)) {
			t.Errorf("prefix %v from %q unexpectedly matched %s", p, tt.cidr, tt.noMatch)
		}
	}
}

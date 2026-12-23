package proxy

import (
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// splitBypass splits a comma-, semicolon-, or whitespace-separated bypass list
// into individual trimmed rules.
func splitBypass(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
}

// matchBypass reports whether target matches any bypass rule in rules.
//
// Supported rule formats:
//   - "*" (bypass everything)
//   - "<local>" (simple hostnames without dots, excluding IP literals)
//   - IPv4/IPv6 CIDR prefixes, including macOS short IPv4 notation ("169.254/16", "10/8")
//   - Exact IPv4/IPv6 addresses with optional port ("127.0.0.1", "127.0.0.1:8080", "[::1]:8080")
//   - Domains and domain suffixes with optional port ("example.com", ".example.com", "*.example.com:8443")
//   - Wildcard patterns ("192.168.*", "dev-*.example.com")
//   - Optional scheme prefix ("http://example.com:8080")
func matchBypass(target *url.URL, rules []string) bool {
	if target == nil || len(rules) == 0 {
		return false
	}
	scheme := strings.ToLower(target.Scheme)
	host := normalizeHost(target.Hostname())
	if host == "" {
		return false
	}
	port := canonicalPort(target)
	ip, hasIP := parseIPAddr(host)

	for _, raw := range rules {
		if matchRule(raw, scheme, host, port, ip, hasIP) {
			return true
		}
	}
	return false
}

func matchRule(raw, targetScheme, targetHost, targetPort string, targetIP netip.Addr, hasIP bool) bool {
	rule := strings.ToLower(strings.TrimSpace(raw))
	if rule == "" {
		return false
	}
	if rule == "*" {
		return true
	}
	if rule == "<local>" {
		return !hasIP && !strings.Contains(targetHost, ".")
	}

	// Optional scheme prefix (e.g., "http://example.com:8080").
	if idx := strings.Index(rule, "://"); idx >= 0 {
		ruleScheme := rule[:idx]
		if ruleScheme != "" && ruleScheme != targetScheme {
			return false
		}
		rule = rule[idx+3:]
		if slash := strings.IndexByte(rule, '/'); slash >= 0 {
			rule = rule[:slash]
		}
		if rule == "" {
			return false
		}
	}

	// CIDR prefix (including short IPv4 form like "169.254/16").
	if strings.Contains(rule, "/") {
		if prefix, ok := parseCIDRRule(rule); ok {
			return hasIP && prefix.Contains(targetIP)
		}
		return false
	}

	// Optional :port suffix (careful with bare IPv6 addresses).
	ruleHost := rule
	rulePort := ""
	if h, p, ok := splitHostPortSafe(rule); ok {
		if h == "" {
			return false
		}
		ruleHost = h
		rulePort = p
	}

	if rulePort != "" && rulePort != targetPort {
		return false
	}

	ruleHost = normalizeHost(ruleHost)
	if ruleHost == "" {
		return false
	}

	// Exact IP address match.
	if ruleIP, ok := parseIPAddr(ruleHost); ok {
		return hasIP && ruleIP == targetIP
	}

	// Simple leading "*.domain" suffix match when there are no other wildcards.
	if strings.HasPrefix(ruleHost, "*.") && !strings.ContainsAny(ruleHost[2:], "*?") {
		if hasIP {
			return false
		}
		suffix := ruleHost[1:] // ".domain"
		return strings.HasSuffix(targetHost, suffix)
	}

	// General wildcard pattern (e.g., "192.168.*", "dev-*.example.com", "*.corp.*").
	if strings.ContainsAny(ruleHost, "*?") {
		return matchGlob(ruleHost, targetHost)
	}

	// Domain / suffix match (httpproxy semantics):
	// ".example.com" matches subdomains only ("a.example.com").
	// "example.com" matches "example.com" and subdomains ("a.example.com").
	if hasIP {
		return false
	}
	if strings.HasPrefix(ruleHost, ".") {
		return strings.HasSuffix(targetHost, ruleHost)
	}
	return targetHost == ruleHost || strings.HasSuffix(targetHost, "."+ruleHost)
}

// parseCIDRRule parses standard IPv4/IPv6 CIDR notation as well as macOS
// shorthand IPv4 prefixes such as "169.254/16" or "10/8".
func parseCIDRRule(s string) (netip.Prefix, bool) {
	if p, err := netip.ParsePrefix(s); err == nil {
		if p.Addr().Is4In6() {
			if p.Bits() >= 96 {
				unmapped := netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
				return unmapped, unmapped.IsValid()
			}
			// A prefix shorter than /96 on an IPv4-mapped IPv6 address covers
			// the entire ::ffff:0:0/96 IPv4 space if it contains ::ffff:0.0.0.0.
			if p.Contains(netip.MustParseAddr("::ffff:0.0.0.0")) {
				return netip.PrefixFrom(netip.AddrFrom4([4]byte{}), 0), true
			}
		}
		return p, p.IsValid()
	}
	ipPart, bitsPart, ok := strings.Cut(s, "/")
	if !ok || strings.Contains(ipPart, ":") {
		return netip.Prefix{}, false
	}
	bits, err := strconv.Atoi(bitsPart)
	if err != nil || bits < 0 || bits > 32 {
		return netip.Prefix{}, false
	}
	parts := strings.Split(ipPart, ".")
	if len(parts) < 1 || len(parts) > 3 {
		return netip.Prefix{}, false
	}
	var octets [4]byte
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || n > 255 {
			return netip.Prefix{}, false
		}
		octets[i] = byte(n)
	}
	return netip.PrefixFrom(netip.AddrFrom4(octets), bits), true
}

// matchGlob matches s against pattern supporting '*' (zero or more chars) and
// '?' (single byte) in linear time.
func matchGlob(pattern, s string) bool {
	pi, si := 0, 0
	starIdx, matchIdx := -1, 0
	for si < len(s) {
		if pi < len(pattern) && (pattern[pi] == '?' || pattern[pi] == s[si]) {
			pi++
			si++
		} else if pi < len(pattern) && pattern[pi] == '*' {
			starIdx = pi
			matchIdx = si
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
		} else {
			return false
		}
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

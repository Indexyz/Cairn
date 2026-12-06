package domain

import (
	"fmt"
	"net/netip"
	"strings"
)

// NormalizeNetworkAllowlist trims, validates, canonicalizes and deduplicates
// allowlist entries. Each entry must be an IPv4 address/CIDR, IPv6 address/CIDR,
// domain name, or wildcard domain (*.example.com).
func NormalizeNetworkAllowlist(entries []string) ([]string, *ValidationError) {
	if len(entries) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]bool, len(entries))
	normalized := make([]string, 0, len(entries))
	for index, raw := range entries {
		entry, err := normalizeNetworkAllowlistEntry(raw)
		if err != nil {
			return nil, fieldError(fmt.Sprintf("network_allowlist.%d", index), err.Error(), raw)
		}
		if entry == "" || seen[entry] {
			continue
		}
		seen[entry] = true
		normalized = append(normalized, entry)
	}
	return normalized, nil
}

func normalizeNetworkAllowlistEntry(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return "", fmt.Errorf("invalid allowlist entry %q: whitespace is not allowed", raw)
	}
	if strings.Contains(trimmed, "://") {
		return "", fmt.Errorf("invalid allowlist entry %q: do not include a URL scheme", raw)
	}
	// Strip optional brackets around bare IPv6 addresses like [2001:db8::1].
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
		inner := trimmed[1 : len(trimmed)-1]
		if addr, err := netip.ParseAddr(inner); err == nil && addr.Is6() && addr.Zone() == "" {
			return addr.String(), nil
		}
		return "", fmt.Errorf("invalid IPv6 address %q", raw)
	}
	// CIDR (IPv4 or IPv6).
	if strings.Contains(trimmed, "/") {
		prefix, err := netip.ParsePrefix(trimmed)
		if err != nil || prefix.Addr().Zone() != "" {
			return "", fmt.Errorf("invalid CIDR %q", raw)
		}
		return prefix.Masked().String(), nil
	}
	// Single IP (IPv4 or IPv6).
	if addr, err := netip.ParseAddr(trimmed); err == nil {
		if addr.Zone() != "" {
			return "", fmt.Errorf("IPv6 zone identifiers are not supported in %q", raw)
		}
		return addr.String(), nil
	}
	// Domain or wildcard domain (*.example.com).
	if strings.Contains(trimmed, ":") {
		return "", fmt.Errorf("invalid allowlist entry %q: ports are not allowed (use IPv4, IPv6, CIDR or domain)", raw)
	}
	domain := strings.ToLower(strings.TrimSuffix(trimmed, "."))
	wildcard := false
	if strings.HasPrefix(domain, "*.") {
		wildcard = true
		domain = strings.TrimPrefix(domain, "*.")
	}
	if !isValidDomain(domain, wildcard) {
		return "", fmt.Errorf("invalid allowlist entry %q: must be an IPv4/IPv6 address, CIDR, or domain name", raw)
	}
	if wildcard {
		return "*." + domain, nil
	}
	return domain, nil
}

func isValidDomain(domain string, wildcard bool) bool {
	if len(domain) == 0 || len(domain) > 253 {
		return false
	}
	labels := strings.Split(domain, ".")
	// Wildcard entries require at least two labels after "*." (e.g. *.example.com).
	if wildcard && len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			ch := label[i]
			if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-') {
				return false
			}
		}
	}
	// Reject all-numeric final label so malformed IPv4 like "999.999.999.999" isn't accepted as a domain.
	last := labels[len(labels)-1]
	allDigits := true
	for i := 0; i < len(last); i++ {
		if last[i] < '0' || last[i] > '9' {
			allDigits = false
			break
		}
	}
	return !allDigits
}

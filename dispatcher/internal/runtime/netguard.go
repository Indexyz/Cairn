package runtime

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/netip"
	"net/url"
	"sort"
	"strings"

	"github.com/Indexyz/Cairn/dispatcher/internal/config"
)

//go:embed netguard.py
var netguardScript string

const (
	netguardPrefix     = "cairn-net-"
	netguardDir        = "/etc/cairn-netguard"
	netguardScriptPath = netguardDir + "/guard.py"
	netguardPolicyPath = netguardDir + "/policy.json"
	netguardReadyPath  = netguardDir + "/ready"
	labelRole          = "cairn.role"
	labelProjectID     = "cairn.project_id"
	labelPolicyEnabled = "cairn.network_allowlist_enabled"
	labelPolicyHash    = "cairn.network_policy_hash"
)

// NetworkPolicy describes the per-project container egress allowlist.
type NetworkPolicy struct {
	Enabled   bool
	Allowlist []string
}

// ParsedNetworkPolicy splits an allowlist into canonical IPv4, IPv6, and domain
// sets plus a deterministic content hash.
type ParsedNetworkPolicy struct {
	Enabled bool     `json:"-"`
	IPv4    []string `json:"ipv4"`
	IPv6    []string `json:"ipv6"`
	Domains []string `json:"domains"`
	Hash    string   `json:"hash"`
}

// ParseNetworkPolicy classifies and deduplicates allowlist entries into IPv4,
// IPv6, and domain rules and computes a stable hash.
func ParseNetworkPolicy(policy *NetworkPolicy) ParsedNetworkPolicy {
	parsed := ParsedNetworkPolicy{
		IPv4:    []string{},
		IPv6:    []string{},
		Domains: []string{},
	}
	if policy == nil || !policy.Enabled {
		return parsed
	}
	parsed.Enabled = true
	seenV4 := map[string]bool{}
	seenV6 := map[string]bool{}
	seenDomain := map[string]bool{}

	for _, raw := range policy.Allowlist {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if strings.HasPrefix(entry, "[") && strings.HasSuffix(entry, "]") {
			entry = entry[1 : len(entry)-1]
		}
		if strings.Contains(entry, "/") {
			if prefix, err := netip.ParsePrefix(entry); err == nil && prefix.Addr().Zone() == "" {
				canonical := prefix.Masked().String()
				if prefix.Addr().Is4() {
					if !seenV4[canonical] {
						seenV4[canonical] = true
						parsed.IPv4 = append(parsed.IPv4, canonical)
					}
				} else {
					if !seenV6[canonical] {
						seenV6[canonical] = true
						parsed.IPv6 = append(parsed.IPv6, canonical)
					}
				}
				continue
			}
		}
		if addr, err := netip.ParseAddr(entry); err == nil && addr.Zone() == "" {
			canonical := addr.String()
			if addr.Is4() {
				if !seenV4[canonical] {
					seenV4[canonical] = true
					parsed.IPv4 = append(parsed.IPv4, canonical)
				}
			} else {
				if !seenV6[canonical] {
					seenV6[canonical] = true
					parsed.IPv6 = append(parsed.IPv6, canonical)
				}
			}
			continue
		}
		domain := strings.ToLower(strings.TrimSuffix(entry, "."))
		if domain != "" && !seenDomain[domain] {
			seenDomain[domain] = true
			parsed.Domains = append(parsed.Domains, domain)
		}
	}

	sort.Strings(parsed.IPv4)
	sort.Strings(parsed.IPv6)
	sort.Strings(parsed.Domains)

	hasher := sha256.New()
	_, _ = hasher.Write([]byte("v1\n"))
	for _, item := range parsed.IPv4 {
		_, _ = hasher.Write([]byte("4:" + item + "\n"))
	}
	for _, item := range parsed.IPv6 {
		_, _ = hasher.Write([]byte("6:" + item + "\n"))
	}
	for _, item := range parsed.Domains {
		_, _ = hasher.Write([]byte("d:" + item + "\n"))
	}
	parsed.Hash = hex.EncodeToString(hasher.Sum(nil))
	return parsed
}

// MarshalJSONPayload serializes the policy document consumed by netguard.py.
func (parsed ParsedNetworkPolicy) MarshalJSONPayload() (string, error) {
	encoded, err := json.MarshalIndent(parsed, "", "  ")
	if err != nil {
		return "", err
	}
	return string(encoded) + "\n", nil
}

// BuildEffectiveNetworkPolicy merges the project allowlist with the LLM API and
// remote MCP server hosts required for the worker harness to operate.
func BuildEffectiveNetworkPolicy(enabled bool, projectAllowlist []string, workers []config.WorkerConfig, activeWorker *config.WorkerConfig) *NetworkPolicy {
	if !enabled {
		return nil
	}
	merged := make([]string, 0, len(projectAllowlist)+len(workers)+2)
	merged = append(merged, projectAllowlist...)
	merged = append(merged, ExtractEndpointAllowlist(workers, activeWorker)...)
	return &NetworkPolicy{
		Enabled:   true,
		Allowlist: merged,
	}
}

var llmBaseURLEnvKeys = []string{
	"ANTHROPIC_BASE_URL",
	"CODEX_BASE_URL",
	"PI_BASE_URL",
}

// ExtractEndpointAllowlist extracts hostnames/IPs from worker LLM base URLs and
// remote MCP server URLs so the agent harness can reach its model and tools.
func ExtractEndpointAllowlist(workers []config.WorkerConfig, activeWorker *config.WorkerConfig) []string {
	seen := map[string]bool{}
	var hosts []string
	addHost := func(rawURL string) {
		host := hostFromURL(rawURL)
		if host == "" || seen[host] {
			return
		}
		seen[host] = true
		hosts = append(hosts, host)
	}
	inspectWorker := func(worker *config.WorkerConfig) {
		if worker == nil {
			return
		}
		for _, key := range llmBaseURLEnvKeys {
			if value := strings.TrimSpace(worker.Env[key]); value != "" {
				addHost(value)
			}
		}
		if rawMCP := strings.TrimSpace(worker.Env["MCP_CONFIG"]); rawMCP != "" {
			var doc struct {
				Servers map[string]struct {
					URL string `json:"url"`
				} `json:"mcpServers"`
			}
			if err := json.Unmarshal([]byte(rawMCP), &doc); err == nil {
				for _, srv := range doc.Servers {
					if strings.TrimSpace(srv.URL) != "" {
						addHost(srv.URL)
					}
				}
			}
		}
	}
	inspectWorker(activeWorker)
	for index := range workers {
		inspectWorker(&workers[index])
	}
	sort.Strings(hosts)
	return hosts
}

func hostFromURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return ""
	}
	host := parsed.Hostname()
	if host == "" {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

func filterOutCap(caps []string, drop string) []string {
	if len(caps) == 0 {
		return nil
	}
	dropUpper := strings.ToUpper(strings.TrimPrefix(drop, "CAP_"))
	out := make([]string, 0, len(caps))
	for _, capName := range caps {
		normalized := strings.ToUpper(strings.TrimPrefix(strings.TrimSpace(capName), "CAP_"))
		if normalized == dropUpper {
			continue
		}
		out = append(out, capName)
	}
	return out
}

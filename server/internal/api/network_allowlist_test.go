package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Indexyz/Cairn/server/internal/domain"
)

func TestNetworkAllowlistValidation(t *testing.T) {
	valid := []struct {
		in   []string
		want []string
	}{
		{
			in:   []string{"10.0.0.1", "192.168.1.5/24", "2001:db8::1", "[2001:db8::2]", "2001:db8:1::1/48", "Example.COM.", "*.Sub.Example.com", "10.0.0.1", "  "},
			want: []string{"10.0.0.1", "192.168.1.0/24", "2001:db8::1", "2001:db8::2", "2001:db8:1::/48", "example.com", "*.sub.example.com"},
		},
		{
			in:   []string{"localhost"},
			want: []string{"localhost"},
		},
	}
	for _, tc := range valid {
		got, err := domain.NormalizeNetworkAllowlist(tc.in)
		if err != nil {
			t.Fatalf("unexpected error for %v: %v", tc.in, err)
		}
		if len(got) != len(tc.want) {
			t.Fatalf("got %v, want %v", got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("entry %d: got %q, want %q", i, got[i], tc.want[i])
			}
		}
	}

	invalid := []string{
		"http://example.com",
		"https://10.0.0.1",
		"example.com:443",
		"example.com/path",
		"*",
		"*.com",
		"*.*.example.com",
		"foo*.example.com",
		"999.999.999.999",
		"10.0.0.1/99",
		"bad host",
		"[not-ipv6]",
		"fe80::1%eth0",
	}
	for _, entry := range invalid {
		if _, err := domain.NormalizeNetworkAllowlist([]string{entry}); err == nil {
			t.Fatalf("expected error for invalid entry %q", entry)
		}
	}
}

func TestProjectNetworkAllowlistAPI(t *testing.T) {
	client := newTestApp(t)

	// Create project with allowlist enabled.
	code, body := client.request(t, http.MethodPost, "/api/projects", map[string]any{
		"title":                     "Restricted Target",
		"origin":                    "10.0.0.5",
		"goal":                      "find flag",
		"network_allowlist_enabled": true,
		"network_allowlist":         []string{"10.0.0.5", "2001:db8::/32", "Example.COM", "*.target.local"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", code, string(body))
	}
	var detail domain.ProjectDetail
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if !detail.Project.NetworkAllowlistEnabled {
		t.Fatalf("expected network_allowlist_enabled=true")
	}
	wantList := []string{"10.0.0.5", "2001:db8::/32", "example.com", "*.target.local"}
	if len(detail.Project.NetworkAllowlist) != len(wantList) {
		t.Fatalf("got %v, want %v", detail.Project.NetworkAllowlist, wantList)
	}
	for i := range wantList {
		if detail.Project.NetworkAllowlist[i] != wantList[i] {
			t.Fatalf("index %d: got %q, want %q", i, detail.Project.NetworkAllowlist[i], wantList[i])
		}
	}

	// Fork carries over allowlist settings.
	code, body = client.request(t, http.MethodPost, "/api/projects/"+detail.Project.ID+"/fork", map[string]any{})
	if code != http.StatusCreated {
		t.Fatalf("fork status=%d body=%s", code, string(body))
	}
	var forked domain.ProjectDetail
	if err := json.Unmarshal(body, &forked); err != nil {
		t.Fatalf("decode fork: %v", err)
	}
	if !forked.Project.NetworkAllowlistEnabled || len(forked.Project.NetworkAllowlist) != len(wantList) {
		t.Fatalf("fork did not preserve allowlist: enabled=%v list=%v", forked.Project.NetworkAllowlistEnabled, forked.Project.NetworkAllowlist)
	}

	// Update allowlist via PUT.
	code, body = client.request(t, http.MethodPut, "/api/projects/"+detail.Project.ID+"/network_allowlist", map[string]any{
		"enabled":   false,
		"allowlist": []string{"192.168.0.0/16"},
	})
	if code != http.StatusOK {
		t.Fatalf("update status=%d body=%s", code, string(body))
	}
	var updated domain.ProjectMeta
	if err := json.Unmarshal(body, &updated); err != nil {
		t.Fatalf("decode update: %v", err)
	}
	if updated.NetworkAllowlistEnabled || len(updated.NetworkAllowlist) != 1 || updated.NetworkAllowlist[0] != "192.168.0.0/16" {
		t.Fatalf("unexpected updated meta: %+v", updated)
	}

	// Invalid entry returns 422.
	code, body = client.request(t, http.MethodPut, "/api/projects/"+detail.Project.ID+"/network_allowlist", map[string]any{
		"enabled":   true,
		"allowlist": []string{"https://evil.com"},
	})
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d body=%s", code, string(body))
	}

	// Completed project cannot change allowlist (409).
	code, body = client.request(t, http.MethodPost, "/api/projects/"+detail.Project.ID+"/complete", map[string]any{
		"from":        []string{"origin"},
		"description": "done",
		"worker":      "tester",
	})
	if code != http.StatusOK {
		t.Fatalf("complete status=%d body=%s", code, string(body))
	}
	code, body = client.request(t, http.MethodPut, "/api/projects/"+detail.Project.ID+"/network_allowlist", map[string]any{
		"enabled":   true,
		"allowlist": []string{"10.0.0.1"},
	})
	if code != http.StatusConflict {
		t.Fatalf("expected 409, got %d body=%s", code, string(body))
	}
}

package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func (harness *testApp) jsonAuth(t *testing.T, method, path, token string, body any) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, harness.server.URL+"/api"+path, reader)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if body != nil {
		request.Header.Set("content-type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	payload := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatalf("decode %s %s: %v (%s)", method, path, err, raw)
		}
	}
	return response.StatusCode, payload
}

func assetByID(t *testing.T, payload map[string]any, id string) map[string]any {
	t.Helper()
	assets, ok := payload["assets"].([]any)
	if !ok {
		t.Fatalf("payload has no assets: %v", payload)
	}
	for _, item := range assets {
		asset := item.(map[string]any)
		if asset["id"] == id {
			return asset
		}
	}
	t.Fatalf("asset %s not found in %v", id, payload)
	return nil
}

func TestAssetUpsertDeduplicatesAndInfersParent(t *testing.T) {
	harness := newTestApp(t)
	projectID := harness.createProject(t)

	status, root := harness.json(t, http.MethodPost, "/projects/"+projectID+"/assets",
		map[string]any{"kind": "root_domain", "value": "Example.COM."})
	if status != http.StatusCreated || root["id"] != "a001" || root["value"] != "example.com" {
		t.Fatalf("root upsert status=%d payload=%v", status, root)
	}

	status, sub := harness.json(t, http.MethodPost, "/projects/"+projectID+"/assets",
		map[string]any{"kind": "subdomain", "value": "a.example.com", "attrs": map[string]string{"note": "seen"}})
	if status != http.StatusCreated || sub["id"] != "a002" {
		t.Fatalf("subdomain upsert status=%d payload=%v", status, sub)
	}
	if sub["parent_id"] != "a001" {
		t.Fatalf("parent not inferred: %v", sub)
	}
	if sub["coverage"] != "untested" {
		t.Fatalf("coverage = %v", sub["coverage"])
	}

	status, again := harness.json(t, http.MethodPost, "/projects/"+projectID+"/assets",
		map[string]any{"kind": "subdomain", "value": "A.example.com", "attrs": map[string]string{"port": "443"}})
	if status != http.StatusOK || again["id"] != "a002" {
		t.Fatalf("dedup upsert status=%d payload=%v", status, again)
	}
	attrs := again["attrs"].(map[string]any)
	if attrs["note"] != "seen" || attrs["port"] != "443" {
		t.Fatalf("attrs not merged: %v", attrs)
	}

	status, listed := harness.json(t, http.MethodGet, "/projects/"+projectID+"/assets", nil)
	if status != http.StatusOK {
		t.Fatalf("list status=%d payload=%v", status, listed)
	}
	coverage := listed["coverage"].(map[string]any)
	if coverage["total"] != float64(2) || coverage["untested"] != float64(2) {
		t.Fatalf("coverage = %v", coverage)
	}
}

func TestAssetAnchorsDriveCoverageAndFactInheritance(t *testing.T) {
	harness := newTestApp(t)
	projectID := harness.createProject(t)

	status, asset := harness.json(t, http.MethodPost, "/projects/"+projectID+"/assets",
		map[string]any{"kind": "ip", "value": "10.0.0.7"})
	if status != http.StatusCreated || asset["value"] != "10.0.0.7" {
		t.Fatalf("ip upsert status=%d payload=%v", status, asset)
	}
	assetID := asset["id"].(string)

	status, intent := harness.json(t, http.MethodPost, "/projects/"+projectID+"/intents",
		map[string]any{"from": []string{"origin"}, "description": "scan host", "creator": "reasoner", "asset_ids": []string{assetID}})
	if status != http.StatusCreated {
		t.Fatalf("intent status=%d payload=%v", status, intent)
	}
	if ids, _ := intent["asset_ids"].([]any); len(ids) != 1 || ids[0] != assetID {
		t.Fatalf("intent asset_ids = %v", intent["asset_ids"])
	}

	_, listed := harness.json(t, http.MethodGet, "/projects/"+projectID+"/assets", nil)
	if got := assetByID(t, listed, assetID)["coverage"]; got != "in_progress" {
		t.Fatalf("coverage after declare = %v", got)
	}

	status, _ = harness.json(t, http.MethodPost, "/projects/"+projectID+"/intents/i001/heartbeat",
		map[string]any{"worker": "explorer"})
	if status != http.StatusOK {
		t.Fatalf("heartbeat status=%d", status)
	}
	status, concluded := harness.json(t, http.MethodPost, "/projects/"+projectID+"/intents/i001/conclude",
		map[string]any{"worker": "explorer", "description": "host is alive"})
	if status != http.StatusOK {
		t.Fatalf("conclude status=%d payload=%v", status, concluded)
	}
	fact := concluded["fact"].(map[string]any)
	if ids, _ := fact["asset_ids"].([]any); len(ids) != 1 || ids[0] != assetID {
		t.Fatalf("fact did not inherit assets: %v", fact)
	}

	_, listed = harness.json(t, http.MethodGet, "/projects/"+projectID+"/assets?coverage=tested", nil)
	tested := assetByID(t, listed, assetID)
	if tested["coverage"] != "tested" {
		t.Fatalf("coverage after conclude = %v", tested["coverage"])
	}
	if ids, _ := tested["fact_ids"].([]any); len(ids) != 1 || ids[0] != "f001" {
		t.Fatalf("asset fact_ids = %v", tested["fact_ids"])
	}

	_, detail := harness.json(t, http.MethodGet, "/projects/"+projectID, nil)
	assets, _ := detail["assets"].([]any)
	if len(assets) != 1 {
		t.Fatalf("project detail assets = %v", detail["assets"])
	}

	status, exported := harness.request(t, http.MethodGet, "/projects/"+projectID+"/export?format=yaml", nil)
	if status != http.StatusOK || !strings.Contains(string(exported), "assets:") || !strings.Contains(string(exported), "coverage: tested") {
		t.Fatalf("export status=%d body=%s", status, exported)
	}
}

func TestAssetValidationRejectsBadPayloads(t *testing.T) {
	harness := newTestApp(t)
	projectID := harness.createProject(t)

	status, payload := harness.json(t, http.MethodPost, "/projects/"+projectID+"/assets",
		map[string]any{"kind": "server", "value": "example.com"})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("unknown kind status=%d payload=%v", status, payload)
	}
	status, payload = harness.json(t, http.MethodPost, "/projects/"+projectID+"/assets",
		map[string]any{"kind": "ip", "value": "999.1.1.1"})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("bad ip status=%d payload=%v", status, payload)
	}
	status, payload = harness.json(t, http.MethodPost, "/projects/"+projectID+"/assets",
		map[string]any{"kind": "subdomain", "value": "a.example.com", "parent_id": "a404"})
	if status != http.StatusNotFound {
		t.Fatalf("unknown parent status=%d payload=%v", status, payload)
	}
	status, payload = harness.json(t, http.MethodPost, "/projects/"+projectID+"/intents",
		map[string]any{"from": []string{"origin"}, "description": "x", "creator": "reasoner", "asset_ids": []string{"a404"}})
	if status != http.StatusNotFound {
		t.Fatalf("unknown asset on intent status=%d payload=%v", status, payload)
	}
}

func TestAssetAgentTokenScopesWritesToTheLease(t *testing.T) {
	harness := newTestApp(t)
	projectID := harness.createProject(t)
	otherID := harness.createProject(t)

	status, _ := harness.json(t, http.MethodPost, "/projects/"+projectID+"/intents",
		map[string]any{"from": []string{"origin"}, "description": "explore", "creator": "reasoner"})
	if status != http.StatusCreated {
		t.Fatalf("intent status=%d", status)
	}
	status, _ = harness.json(t, http.MethodPost, "/projects/"+projectID+"/intents/i001/heartbeat",
		map[string]any{"worker": "explorer"})
	if status != http.StatusOK {
		t.Fatalf("heartbeat status=%d", status)
	}

	status, minted := harness.json(t, http.MethodPost, "/projects/"+projectID+"/intents/i001/agent_token",
		map[string]any{"worker": "explorer"})
	if status != http.StatusCreated || minted["token"] == "" {
		t.Fatalf("mint status=%d payload=%v", status, minted)
	}
	token := minted["token"].(string)

	// A worker without the lease cannot mint.
	status, _ = harness.json(t, http.MethodPost, "/projects/"+projectID+"/intents/i001/agent_token",
		map[string]any{"worker": "intruder"})
	if status != http.StatusConflict {
		t.Fatalf("mint without lease status=%d", status)
	}

	status, asset := harness.jsonAuth(t, http.MethodPost, "/projects/"+projectID+"/assets", token,
		map[string]any{"kind": "subdomain", "value": "b.example.com", "intent_ids": []string{"i999"}, "source": "spoofed"})
	if status != http.StatusCreated {
		t.Fatalf("agent upsert status=%d payload=%v", status, asset)
	}
	if asset["source"] != "explorer" {
		t.Fatalf("source not taken from token: %v", asset)
	}
	if ids, _ := asset["intent_ids"].([]any); len(ids) != 1 || ids[0] != "i001" {
		t.Fatalf("agent anchoring escaped its lease: %v", asset["intent_ids"])
	}

	status, _ = harness.jsonAuth(t, http.MethodPost, "/projects/"+otherID+"/assets", token,
		map[string]any{"kind": "ip", "value": "10.0.0.9"})
	if status != http.StatusForbidden {
		t.Fatalf("cross-project write status=%d", status)
	}

	status, _ = harness.jsonAuth(t, http.MethodPost, "/projects/"+projectID+"/assets", "deadbeef",
		map[string]any{"kind": "ip", "value": "10.0.0.10"})
	if status != http.StatusUnauthorized {
		t.Fatalf("invalid token status=%d", status)
	}

	status, _ = harness.jsonAuth(t, http.MethodDelete, "/projects/"+projectID+"/assets/"+asset["id"].(string), token, nil)
	if status != http.StatusForbidden {
		t.Fatalf("agent delete status=%d", status)
	}

	status, _ = harness.json(t, http.MethodDelete, "/projects/"+projectID+"/assets/"+asset["id"].(string), nil)
	if status != http.StatusNoContent {
		t.Fatalf("ui delete status=%d", status)
	}
	_, listed := harness.json(t, http.MethodGet, "/projects/"+projectID+"/assets", nil)
	if assets, _ := listed["assets"].([]any); len(assets) != 0 {
		t.Fatalf("asset not deleted: %v", listed["assets"])
	}
}

func TestReasonAgentTokenRequiresReasonLease(t *testing.T) {
	harness := newTestApp(t)
	projectID := harness.createProject(t)

	status, _ := harness.json(t, http.MethodPost, "/projects/"+projectID+"/reason/agent_token",
		map[string]any{"worker": "reasoner"})
	if status != http.StatusConflict {
		t.Fatalf("mint without reason lease status=%d", status)
	}

	status, _ = harness.json(t, http.MethodPost, "/projects/"+projectID+"/reason/claim",
		map[string]any{"worker": "reasoner", "trigger": "initial"})
	if status != http.StatusOK {
		t.Fatalf("claim status=%d", status)
	}
	status, minted := harness.json(t, http.MethodPost, "/projects/"+projectID+"/reason/agent_token",
		map[string]any{"worker": "reasoner"})
	if status != http.StatusCreated || minted["intent_id"] != nil {
		t.Fatalf("mint status=%d payload=%v", status, minted)
	}
	token := minted["token"].(string)

	status, asset := harness.jsonAuth(t, http.MethodPost, "/projects/"+projectID+"/assets", token,
		map[string]any{"kind": "root_domain", "value": "example.com"})
	if status != http.StatusCreated {
		t.Fatalf("reason upsert status=%d payload=%v", status, asset)
	}
	if ids, _ := asset["intent_ids"].([]any); len(ids) != 0 {
		t.Fatalf("reason token anchored an intent: %v", asset["intent_ids"])
	}
}

func TestForkCopiesAssetGraph(t *testing.T) {
	harness := newTestApp(t)
	projectID := harness.createProject(t)
	_, root := harness.json(t, http.MethodPost, "/projects/"+projectID+"/assets",
		map[string]any{"kind": "root_domain", "value": "example.com"})
	_, sub := harness.json(t, http.MethodPost, "/projects/"+projectID+"/assets",
		map[string]any{"kind": "subdomain", "value": "a.example.com"})
	if sub["parent_id"] != root["id"] {
		t.Fatalf("parent not inferred: %v", sub)
	}

	status, forked := harness.json(t, http.MethodPost, "/projects/"+projectID+"/fork", map[string]any{})
	if status != http.StatusCreated {
		t.Fatalf("fork status=%d payload=%v", status, forked)
	}
	forkID := forked["project"].(map[string]any)["id"].(string)
	_, listed := harness.json(t, http.MethodGet, "/projects/"+forkID+"/assets", nil)
	assets, _ := listed["assets"].([]any)
	if len(assets) != 2 {
		t.Fatalf("fork assets = %v", listed["assets"])
	}
	parents := map[string]string{}
	for _, item := range assets {
		asset := item.(map[string]any)
		parents[asset["value"].(string)] = ""
		if parent, ok := asset["parent_id"].(string); ok {
			parents[asset["value"].(string)] = parent
		}
		if ids, _ := asset["intent_ids"].([]any); len(ids) != 0 {
			t.Fatalf("fork carried intent anchors: %v", asset)
		}
	}
	subParent := parents["a.example.com"]
	if subParent == "" {
		t.Fatalf("fork lost the parent link: %v", listed["assets"])
	}
	_, parentAsset := harness.json(t, http.MethodGet, "/projects/"+forkID+"/assets/"+subParent, nil)
	if parentAsset["value"] != "example.com" {
		t.Fatalf("fork parent resolves outside the fork: %v", parentAsset)
	}
}

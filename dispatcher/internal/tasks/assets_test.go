package tasks

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Indexyz/Cairn/dispatcher/internal/config"
	"github.com/Indexyz/Cairn/dispatcher/internal/protocol"
	"github.com/Indexyz/Cairn/dispatcher/internal/runtime"
)

func decodeMCP(t *testing.T, raw string) map[string]map[string]any {
	t.Helper()
	var document struct {
		Servers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(raw), &document); err != nil {
		t.Fatalf("decode mcp config %q: %v", raw, err)
	}
	return document.Servers
}

func TestTaskWorkerInjectsAssetServerWithScopedEnv(t *testing.T) {
	dispatch := testConfig()
	worker := dispatch.Workers[0]
	worker.Env = map[string]string{"MCP_CONFIG": `{"mcpServers":{"fs":{"command":"mcp-fs"}}}`}

	scoped := taskWorker(dispatch, &worker, "proj_001", "i001", "tok-1")

	servers := decodeMCP(t, scoped.Env["MCP_CONFIG"])
	if _, ok := servers["fs"]; !ok {
		t.Fatalf("configured server dropped: %v", servers)
	}
	assets, ok := servers[assetsMCPServerName]
	if !ok {
		t.Fatalf("asset server missing: %v", servers)
	}
	if assets["command"] != assetsMCPDefaultCommand || assets["type"] != "stdio" {
		t.Fatalf("asset server entry = %v", assets)
	}
	env := assets["env"].(map[string]any)
	for key, want := range map[string]string{
		"CAIRN_SERVER_URL": dispatch.Server,
		"CAIRN_PROJECT_ID": "proj_001",
		"CAIRN_INTENT_ID":  "i001",
		"CAIRN_WORKER":     worker.Name,
		"CAIRN_TOKEN":      "tok-1",
	} {
		if env[key] != want {
			t.Fatalf("env %s = %v, want %q", key, env[key], want)
		}
	}
	if scoped.Env["CAIRN_TOKEN"] != "tok-1" {
		t.Fatalf("process env = %v", scoped.Env)
	}
	if worker.Env["MCP_CONFIG"] == scoped.Env["MCP_CONFIG"] {
		t.Fatal("task worker must not mutate the shared worker config")
	}
}

func TestTaskWorkerSkipsAssetServerWithoutTokenOrWhenDisabled(t *testing.T) {
	dispatch := testConfig()
	worker := dispatch.Workers[0]
	worker.Env = map[string]string{"MCP_CONFIG": `{"mcpServers":{"fs":{"command":"mcp-fs"}}}`}

	if got := taskWorker(dispatch, &worker, "proj_001", "i001", ""); got != &worker {
		t.Fatal("a run without a token must keep the worker untouched")
	}

	worker.Env["CAIRN_ASSETS_MCP"] = "off"
	if AssetsMCPEnabled(&worker) {
		t.Fatal("CAIRN_ASSETS_MCP=off must disable the asset tools")
	}
	scoped := taskWorker(dispatch, &worker, "proj_001", "i001", "tok-1")
	if servers := decodeMCP(t, scoped.Env["MCP_CONFIG"]); len(servers) != 1 {
		t.Fatalf("disabled run still injected a server: %v", servers)
	}
}

func TestTaskWorkerRepairsInvalidMCPConfig(t *testing.T) {
	dispatch := testConfig()
	worker := dispatch.Workers[0]
	worker.Env = map[string]string{"MCP_CONFIG": "not json", "CAIRN_ASSETS_MCP_COMMAND": "/opt/cairn-mcp-assets"}

	scoped := taskWorker(dispatch, &worker, "proj_001", "", "tok-2")
	servers := decodeMCP(t, scoped.Env["MCP_CONFIG"])
	if servers[assetsMCPServerName]["command"] != "/opt/cairn-mcp-assets" {
		t.Fatalf("command override ignored: %v", servers)
	}
}

func TestProjectNetworkPolicyAllowsTheCairnServer(t *testing.T) {
	dispatch := testConfig()
	worker := dispatch.Workers[0]
	worker.Env = map[string]string{}
	project := testProject()
	project.Project.NetworkAllowlistEnabled = true
	project.Project.NetworkAllowlist = []string{"10.0.0.0/24"}

	policy := projectNetworkPolicy(dispatch, project, &worker)
	if policy == nil || !policy.Enabled {
		t.Fatalf("policy = %v", policy)
	}
	if !containsEntry(policy.Allowlist, "127.0.0.1") {
		t.Fatalf("allowlist = %v", policy.Allowlist)
	}

	worker.Env["CAIRN_ASSETS_MCP"] = "off"
	disabled := projectNetworkPolicy(dispatch, project, &worker)
	if containsEntry(disabled.Allowlist, "127.0.0.1") {
		t.Fatalf("disabled run still opened the server: %v", disabled.Allowlist)
	}
}

func containsEntry(entries []string, want string) bool {
	for _, entry := range entries {
		if entry == want {
			return true
		}
	}
	return false
}

func TestReasonForwardsAssetIDsAndCoverage(t *testing.T) {
	dispatch := testConfig()
	project := testProject()
	project.Intents = nil
	project.Assets = []protocol.Asset{
		{ID: "a001", Kind: "root_domain", Value: "example.com", Coverage: "tested"},
		{ID: "a002", Kind: "subdomain", Value: "a.example.com", Coverage: "untested"},
	}
	client := &fakeClient{project: project}
	backend := &fakeBackend{results: []runtime.ProcessResult{{
		Stdout: `{"accepted":true,"data":{"intents":[{"from":["f001"],"description":"probe","asset_ids":["a002"]}]}}`,
	}}}
	driver := &fakeDriver{}
	useDriver(t, driver)

	outcome := RunReasonTask(dispatch, client, backend, project, "facts: []\n", &dispatch.Workers[0], &runtime.TaskCancellation{})

	if outcome != "success" {
		t.Fatalf("outcome = %q", outcome)
	}
	if len(client.createdAssets) != 1 || len(client.createdAssets[0]) != 1 || client.createdAssets[0][0] != "a002" {
		t.Fatalf("asset ids = %v", client.createdAssets)
	}
	if len(client.mintedTokens) != 1 || !strings.HasPrefix(client.mintedTokens[0], "reason:") {
		t.Fatalf("minted tokens = %v", client.mintedTokens)
	}
	prompt := driver.executePrompt[0]
	if !strings.Contains(prompt, "a.example.com") || !strings.Contains(prompt, `"untested": 1`) {
		t.Fatalf("prompt is missing the asset coverage block: %s", prompt)
	}
	if !strings.Contains(prompt, "cairn-assets") {
		t.Fatalf("prompt is missing the asset tool hint: %s", prompt)
	}
}

func TestReasonKeepsRunningWhenTokenMintFails(t *testing.T) {
	dispatch := testConfig()
	project := testProject()
	project.Intents = nil
	client := &fakeClient{project: project, tokenErr: errMint}
	backend := &fakeBackend{results: []runtime.ProcessResult{{
		Stdout: `{"accepted":true,"data":{"intents":[{"from":["f001"],"description":"probe"}]}}`,
	}}}
	driver := &fakeDriver{}
	useDriver(t, driver)

	outcome := RunReasonTask(dispatch, client, backend, project, "facts: []\n", &dispatch.Workers[0], &runtime.TaskCancellation{})

	if outcome != "success" {
		t.Fatalf("outcome = %q", outcome)
	}
	if strings.Contains(driver.executePrompt[0], "cairn-assets") {
		t.Fatal("prompt must not advertise tools that are not wired")
	}
	for _, write := range backend.writes {
		if strings.HasSuffix(write[1], ".mcp.json") && strings.Contains(write[2], assetsMCPServerName) {
			t.Fatalf("asset server written without a token: %q", write[2])
		}
	}
}

var errMint = &mintError{}

type mintError struct{}

func (*mintError) Error() string { return "mint failed" }

var _ config.WorkerConfig

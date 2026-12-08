// Package tasks holds the bootstrap, reason and explore task runners.
package tasks

import (
	"encoding/json"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Indexyz/Cairn/dispatcher/internal/config"
	"github.com/Indexyz/Cairn/dispatcher/internal/logging"
	"github.com/Indexyz/Cairn/dispatcher/internal/prompting"
	"github.com/Indexyz/Cairn/dispatcher/internal/protocol"
	"github.com/Indexyz/Cairn/dispatcher/internal/runtime"
)

// mcpConfigName is the project-scoped MCP file every agent CLI can read.
// both names: Claude/Pi convention (.mcp.json) and Pi's project config (.pi/mcp.json)
var mcpConfigNames = []string{".mcp.json", ".pi/mcp.json"}

const (
	// assetsMCPServerName is the built-in MCP server key injected per task.
	assetsMCPServerName = "cairn-assets"
	// assetsMCPDefaultCommand is the binary baked into the worker image.
	assetsMCPDefaultCommand = "cairn-mcp-assets"
)

const (
	processCommunicateGrace = 15
	logPreviewLimit         = 1200
)

// GraphSnapshotRoot is where graph snapshots are materialised; tests override it.
var GraphSnapshotRoot = "/tmp/cairn-prompts"

var log = logging.New("cairn.dispatcher.tasks")

// ConcludeWriteResult reports how the conclude write went.
type ConcludeWriteResult struct {
	Status string
	FactID *string
}

// Preview collapses whitespace and truncates long output.
func Preview(text string, limit int) string {
	compact := strings.Join(strings.Fields(text), " ")
	if len(compact) <= limit {
		return compact
	}
	return compact[:limit] + "..."
}

// DidTimeout reports whether the process hit its timeout.
func DidTimeout(result runtime.ProcessResult) bool {
	return !result.Cancelled && (result.TimedOut || result.ReturnCode == 124 || result.ReturnCode == 137)
}

// CancelReason reports why the task was cancelled, if it was.
func CancelReason(result runtime.ProcessResult, cancellation *runtime.TaskCancellation) *string {
	if result.Cancelled {
		if result.CancelReason != nil {
			return result.CancelReason
		}
		return stringPointer("cancelled")
	}
	if cancellation != nil {
		return cancellation.Reason()
	}
	return nil
}

// TaskHealthcheckEnabled reports whether per-task worker probes apply.
func TaskHealthcheckEnabled(dispatch *config.DispatchConfig) bool {
	if dispatch.Runtime.Execution == config.ExecutionLocal {
		return false
	}
	return dispatch.Runtime.WorkerHealthcheck == config.HealthcheckStartupAndTask
}

// WriteGraphSnapshotReference writes the graph YAML into the backend and returns
// the prompt paragraph that points at it.
func WriteGraphSnapshotReference(manager Backend, containerName, graphYAML, phase string) (string, error) {
	path := GraphSnapshotRoot + "/" + phase + "-" + strings.ToLower(uuid.NewString()[:12]) + "/graph.yaml"
	if err := manager.WriteTextFile(containerName, path, graphYAML); err != nil {
		return "", err
	}
	return "The graph YAML snapshot is stored in this file inside the current container:\n\n" +
		path +
		"\n\nBefore using the graph, read the entire file and treat its contents as the YAML snapshot " +
		"for this Graph section.", nil
}

// RunWorkerProcess executes one worker command with lease and cancellation wiring.
func RunWorkerProcess(
	manager Backend,
	containerName string,
	worker *config.WorkerConfig,
	argv []string,
	phase string,
	timeoutSeconds int,
	lease *runtime.HeartbeatLease,
	cancellation *runtime.TaskCancellation,
) (runtime.ProcessResult, error) {
	log.Infof("starting container exec container=%s worker=%s phase=%s timeout=%ds", containerName, worker.Name, phase, timeoutSeconds)
	process, err := manager.BuildExecProcess(containerName, worker.Env, argv, timeoutSeconds, 5)
	if err != nil {
		return runtime.ProcessResult{}, err
	}
	if err := process.Start(); err != nil {
		return runtime.ProcessResult{}, err
	}
	if lease != nil {
		lease.AttachProcess(process)
	}
	if cancellation != nil {
		cancellation.AttachProcess(process)
	}
	defer func() {
		if lease != nil {
			lease.AttachProcess(nil)
		}
		if cancellation != nil {
			cancellation.AttachProcess(nil)
		}
	}()
	return process.Communicate(time.Duration(timeoutSeconds+processCommunicateGrace) * time.Second), nil
}

// ProjectAllowsConcludeFallback reports whether the project can still take writes.
func ProjectAllowsConcludeFallback(client Client, projectID, workerName string, intentID string) bool {
	project, err := client.GetProject(projectID)
	if err != nil {
		return false
	}
	if project.Project.Status == "active" {
		return true
	}
	log.Infof(
		"skip conclude fallback because project is no longer active project=%s intent=%s worker=%s status=%s",
		projectID, intentID, workerName, project.Project.Status,
	)
	return false
}

// assetToolsHint tells the agent about the asset tools when they are wired in.
func assetToolsHint(enabled bool) string {
	if !enabled {
		return "Asset tools are not available in this run."
	}
	return "The `cairn-assets` MCP server is available in this run: call `asset_upsert` for every host, service, app or endpoint you confirm, `asset_list` to read the known assets and their coverage, and `asset_get` for one asset."
}

// assetCoverageBlock renders the asset coverage summary handed to the reason prompt.
func assetCoverageBlock(project *protocol.ProjectDetail) string {
	if project == nil || len(project.Assets) == 0 {
		return prompting.FormatJSONBlock(map[string]any{
			"total": 0, "tested": 0, "in_progress": 0, "untested": 0, "untested_assets": []any{},
		})
	}
	tested, inProgress, untested := 0, 0, 0
	open := make([]map[string]any, 0, len(project.Assets))
	for _, asset := range project.Assets {
		switch asset.Coverage {
		case "tested":
			tested++
		case "in_progress":
			inProgress++
		default:
			untested++
		}
		if asset.Coverage != "tested" && len(open) < 60 {
			open = append(open, map[string]any{"id": asset.ID, "kind": asset.Kind, "value": asset.Value, "coverage": asset.Coverage})
		}
	}
	return prompting.FormatJSONBlock(map[string]any{
		"total": len(project.Assets), "tested": tested, "in_progress": inProgress, "untested": untested,
		"untested_assets": open,
	})
}

// mintIntentToken issues the scoped asset token for one intent run. A failure is
// not fatal: the task keeps running without the asset tools.
func mintIntentToken(client Client, projectID, intentID string, worker *config.WorkerConfig) string {
	if !AssetsMCPEnabled(worker) {
		return ""
	}
	token, err := client.MintIntentAgentToken(projectID, intentID, worker.Name)
	if err != nil {
		log.Warnf("asset tools unavailable project=%s intent=%s worker=%s error=%s", projectID, intentID, worker.Name, err)
		return ""
	}
	return token.Token
}

// mintReasonToken issues the scoped asset token for one reason run.
func mintReasonToken(client Client, projectID string, worker *config.WorkerConfig) string {
	if !AssetsMCPEnabled(worker) {
		return ""
	}
	token, err := client.MintReasonAgentToken(projectID, worker.Name)
	if err != nil {
		log.Warnf("asset tools unavailable project=%s worker=%s reason error=%s", projectID, worker.Name, err)
		return ""
	}
	return token.Token
}

// BestEffortReleaseReason drops a reason lease, tolerating inactive projects.
func BestEffortReleaseReason(client Client, projectID, workerName string) {
	response := client.ReleaseReason(projectID, workerName)
	switch {
	case !response.Ok() && response.StatusCode != 403 && response.StatusCode != 409:
		log.Warnf("reason release failed project=%s worker=%s status=%d", projectID, workerName, response.StatusCode)
	case response.Ok():
		log.Infof("released reason project=%s worker=%s", projectID, workerName)
	default:
		log.Infof("reason release skipped project=%s worker=%s status=%d", projectID, workerName, response.StatusCode)
	}
}

// BestEffortRelease drops an intent claim, tolerating inactive projects.
func BestEffortRelease(client Client, projectID, intentID, workerName string) {
	response := client.Release(projectID, intentID, workerName)
	switch {
	case !response.Ok() && response.StatusCode != 403 && response.StatusCode != 409:
		log.Warnf("release failed project=%s intent=%s worker=%s status=%d", projectID, intentID, workerName, response.StatusCode)
	case response.Ok():
		log.Infof("released intent project=%s intent=%s worker=%s", projectID, intentID, workerName)
	default:
		log.Infof("release skipped project=%s intent=%s worker=%s status=%d", projectID, intentID, workerName, response.StatusCode)
	}
}

// WriteConcludeResult writes a conclusion and logs the outcome.
func WriteConcludeResult(client Client, projectID, intentID, workerName, description, source string, phaseMs int, totalMs *int) string {
	return WriteConcludeResultWithFactID(client, projectID, intentID, workerName, description, source, phaseMs, totalMs).Status
}

// WriteConcludeResultWithFactID writes a conclusion and returns the produced fact id.
func WriteConcludeResultWithFactID(client Client, projectID, intentID, workerName, description, source string, phaseMs int, totalMs *int) ConcludeWriteResult {
	response := client.Conclude(projectID, intentID, workerName, description)
	if response.Ok() {
		var factID *string
		data := response.Data
		if raw, ok := data.(json.RawMessage); ok {
			var decoded map[string]any
			if err := json.Unmarshal(raw, &decoded); err == nil {
				data = decoded
			}
		}
		if object, ok := data.(map[string]any); ok {
			if fact, ok := object["fact"].(map[string]any); ok {
				if id, ok := fact["id"].(string); ok && id != "" {
					factID = &id
				}
			}
		}
		if totalMs == nil {
			log.Infof("intent concluded project=%s intent=%s worker=%s source=%s phase_ms=%d", projectID, intentID, workerName, source, phaseMs)
		} else {
			log.Infof("intent concluded project=%s intent=%s worker=%s source=%s phase_ms=%d total_ms=%d", projectID, intentID, workerName, source, phaseMs, *totalMs)
		}
		return ConcludeWriteResult{Status: "success", FactID: factID}
	}
	if response.StatusCode == 403 {
		log.Infof("project became inactive during conclude project=%s intent=%s worker=%s", projectID, intentID, workerName)
	} else {
		log.Warnf("conclude write failed project=%s intent=%s worker=%s status=%d body=%s", projectID, intentID, workerName, response.StatusCode, response.Text)
	}
	BestEffortRelease(client, projectID, intentID, workerName)
	return ConcludeWriteResult{Status: "failed"}
}

func stringPointer(value string) *string { return &value }

func elapsedMs(started time.Time) int {
	return int(time.Since(started).Milliseconds())
}

// writeMCPConfig drops the merged MCP servers into the project workspace so the
// agent CLI picks them up without a per-agent flag.
func writeMCPConfig(manager Backend, projectID, containerName string, worker *config.WorkerConfig) {
	raw := strings.TrimSpace(worker.Env["MCP_CONFIG"])
	if raw == "" {
		return
	}
	for _, name := range mcpConfigNames {
		target := path.Join(manager.WorkspacePath(projectID), name)
		if err := manager.WriteTextFile(containerName, target, raw); err != nil {
			log.Warnf("write mcp config failed project=%s worker=%s path=%s error=%s", projectID, worker.Name, target, err)
		}
	}
}

// AssetsMCPEnabled reports whether the built-in asset tools are injected for a
// worker. Set CAIRN_ASSETS_MCP=off on the worker to opt out.
func AssetsMCPEnabled(worker *config.WorkerConfig) bool {
	if worker == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(worker.Env["CAIRN_ASSETS_MCP"])) {
	case "0", "off", "false", "no", "disabled":
		return false
	}
	return true
}

// assetsToolsWired reports whether this run really got the asset tools, so a
// prompt never advertises tools the agent cannot call.
func assetsToolsWired(worker *config.WorkerConfig) bool {
	return worker != nil && strings.TrimSpace(worker.Env["CAIRN_TOKEN"]) != ""
}

func assetsMCPCommand(worker *config.WorkerConfig) string {
	if command := strings.TrimSpace(worker.Env["CAIRN_ASSETS_MCP_COMMAND"]); command != "" {
		return command
	}
	return assetsMCPDefaultCommand
}

// taskWorker returns a worker copy whose environment carries the per-task asset
// tool wiring: a scoped token, the project context and an MCP server entry that
// runs cairn-mcp-assets next to the agent CLI.
func taskWorker(dispatch *config.DispatchConfig, worker *config.WorkerConfig, projectID, intentID, token string) *config.WorkerConfig {
	if worker == nil || token == "" || dispatch == nil || strings.TrimSpace(dispatch.Server) == "" || !AssetsMCPEnabled(worker) {
		return worker
	}
	scoped := *worker
	env := make(map[string]string, len(worker.Env)+6)
	for key, value := range worker.Env {
		env[key] = value
	}
	serverEnv := map[string]string{
		"CAIRN_SERVER_URL": dispatch.Server,
		"CAIRN_PROJECT_ID": projectID,
		"CAIRN_INTENT_ID":  intentID,
		"CAIRN_WORKER":     worker.Name,
		"CAIRN_TOKEN":      token,
	}
	for key, value := range serverEnv {
		env[key] = value
	}
	env["MCP_CONFIG"] = withAssetsServer(worker.Env["MCP_CONFIG"], assetsMCPCommand(worker), serverEnv)
	scoped.Env = env
	return &scoped
}

// withAssetsServer adds the built-in stdio server to an MCP_CONFIG document.
func withAssetsServer(raw, command string, serverEnv map[string]string) string {
	document := map[string]any{}
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		if err := json.Unmarshal([]byte(trimmed), &document); err != nil {
			log.Warnf("mcp config is not valid JSON, replacing it with the asset server only error=%s", err)
			document = map[string]any{}
		}
	}
	servers, _ := document["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	servers[assetsMCPServerName] = map[string]any{
		"type":    "stdio",
		"command": command,
		"args":    []string{},
		"env":     serverEnv,
	}
	document["mcpServers"] = servers
	encoded, err := json.Marshal(document)
	if err != nil {
		return raw
	}
	return string(encoded)
}

func serverHost(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}

func projectNetworkPolicy(dispatch *config.DispatchConfig, project *protocol.ProjectDetail, worker *config.WorkerConfig) *runtime.NetworkPolicy {
	if project == nil || !project.Project.NetworkAllowlistEnabled {
		return nil
	}
	var workers []config.WorkerConfig
	if dispatch != nil {
		workers = dispatch.Workers
	}
	policy := runtime.BuildEffectiveNetworkPolicy(true, project.Project.NetworkAllowlist, workers, worker)
	// The in-container asset tools must reach the Cairn server even when the
	// project allowlist only names targets.
	if policy != nil && AssetsMCPEnabled(worker) && dispatch != nil {
		if host := serverHost(dispatch.Server); host != "" {
			policy.Allowlist = append(policy.Allowlist, host)
		}
	}
	return policy
}

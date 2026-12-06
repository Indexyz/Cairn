package runtime

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/errdefs"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/Indexyz/Cairn/dispatcher/internal/config"
)

func TestParseNetworkPolicyAndEndpoints(t *testing.T) {
	workers := []config.WorkerConfig{
		{
			Name: "claude",
			Type: config.WorkerClaudeCode,
			Env: map[string]string{
				"ANTHROPIC_BASE_URL": "https://api.deepseek.com/anthropic",
			},
		},
		{
			Name: "codex",
			Type: config.WorkerCodex,
			Env: map[string]string{
				"CODEX_BASE_URL": "http://10.20.30.40:8080/v1",
			},
		},
	}
	active := &config.WorkerConfig{
		Name: "pi",
		Type: config.WorkerPi,
		Env: map[string]string{
			"PI_BASE_URL": "https://[2001:db8::9]:8443/v1",
			"MCP_CONFIG":  `{"mcpServers":{"remote":{"url":"https://mcp.example.com/sse"},"local":{"command":"mcp-fs"}}}`,
		},
	}

	policy := BuildEffectiveNetworkPolicy(true, []string{
		"192.168.1.10",
		"10.0.0.5/24",
		"2001:db8::1",
		"fd00:1::1/48",
		"Target.Example.COM.",
		"*.internal.local",
	}, workers, active)

	parsed := ParseNetworkPolicy(policy)
	if !parsed.Enabled {
		t.Fatal("expected parsed policy to be enabled")
	}
	wantV4 := []string{"10.0.0.0/24", "10.20.30.40", "192.168.1.10"}
	wantV6 := []string{"2001:db8::1", "2001:db8::9", "fd00:1::/48"}
	wantDomains := []string{"*.internal.local", "api.deepseek.com", "mcp.example.com", "target.example.com"}

	assertSliceEqual(t, "ipv4", parsed.IPv4, wantV4)
	assertSliceEqual(t, "ipv6", parsed.IPv6, wantV6)
	assertSliceEqual(t, "domains", parsed.Domains, wantDomains)
	if parsed.Hash == "" {
		t.Fatal("expected non-empty policy hash")
	}

	// Same entries in different order must produce the exact same hash.
	parsed2 := ParseNetworkPolicy(&NetworkPolicy{
		Enabled:   true,
		Allowlist: []string{"*.internal.local", "192.168.1.10", "mcp.example.com", "fd00:1::/48", "10.0.0.0/24", "api.deepseek.com", "2001:db8::9", "10.20.30.40", "2001:db8::1", "target.example.com"},
	})
	if parsed.Hash != parsed2.Hash {
		t.Fatalf("hash mismatch: %s vs %s", parsed.Hash, parsed2.Hash)
	}
}

func assertSliceEqual(t *testing.T, label string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: got %v, want %v", label, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s[%d]: got %q, want %q", label, i, got[i], want[i])
		}
	}
}

type fakeNetContainer struct {
	id         string
	name       string
	status     string
	config     *container.Config
	hostConfig *container.HostConfig
	files      map[string]string
}

type fakeNetDocker struct {
	mu          sync.Mutex
	seq         int
	containers  map[string]*fakeNetContainer
	execOutputs map[string]string
	execCalls   [][]string
}

func newFakeNetDocker() *fakeNetDocker {
	return &fakeNetDocker{
		containers:  map[string]*fakeNetContainer{},
		execOutputs: map[string]string{},
	}
}

func (api *fakeNetDocker) byNameOrID(ref string) *fakeNetContainer {
	if c, ok := api.containers[ref]; ok {
		return c
	}
	for _, c := range api.containers {
		if c.id == ref {
			return c
		}
	}
	return nil
}

func (api *fakeNetDocker) ContainerCreate(_ context.Context, cfg *container.Config, hostCfg *container.HostConfig, _ *network.NetworkingConfig, _ *ocispec.Platform, name string) (container.CreateResponse, error) {
	api.mu.Lock()
	defer api.mu.Unlock()
	if _, exists := api.containers[name]; exists {
		return container.CreateResponse{}, errdefs.Conflict(errors.New("name is already in use"))
	}
	api.seq++
	id := name + "-id-" + string(rune('0'+api.seq))
	api.containers[name] = &fakeNetContainer{
		id:         id,
		name:       name,
		status:     "created",
		config:     cfg,
		hostConfig: hostCfg,
		files:      map[string]string{},
	}
	return container.CreateResponse{ID: id}, nil
}

func (api *fakeNetDocker) ContainerStart(_ context.Context, ref string, _ container.StartOptions) error {
	api.mu.Lock()
	defer api.mu.Unlock()
	c := api.byNameOrID(ref)
	if c == nil {
		return errdefs.NotFound(errors.New("not found"))
	}
	c.status = "running"
	// Simulate netguard.py writing its ready file on startup.
	if policyJSON, ok := c.files[netguardPolicyPath]; ok {
		if idx := strings.Index(policyJSON, `"hash": "`); idx >= 0 {
			rest := policyJSON[idx+len(`"hash": "`):]
			if end := strings.Index(rest, `"`); end >= 0 {
				c.files[netguardReadyPath] = rest[:end]
			}
		}
	}
	return nil
}

func (api *fakeNetDocker) ContainerInspect(_ context.Context, ref string) (container.InspectResponse, error) {
	api.mu.Lock()
	defer api.mu.Unlock()
	c := api.byNameOrID(ref)
	if c == nil {
		return container.InspectResponse{}, errdefs.NotFound(errors.New("not found"))
	}
	return container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{
			ID:         c.id,
			State:      &container.State{Status: c.status},
			HostConfig: c.hostConfig,
		},
		Config: c.config,
	}, nil
}

func (api *fakeNetDocker) ContainerStop(_ context.Context, ref string, _ container.StopOptions) error {
	api.mu.Lock()
	defer api.mu.Unlock()
	c := api.byNameOrID(ref)
	if c == nil {
		return errdefs.NotFound(errors.New("not found"))
	}
	c.status = "exited"
	return nil
}

func (api *fakeNetDocker) ContainerRemove(_ context.Context, ref string, _ container.RemoveOptions) error {
	api.mu.Lock()
	defer api.mu.Unlock()
	c := api.byNameOrID(ref)
	if c == nil {
		return errdefs.NotFound(errors.New("not found"))
	}
	delete(api.containers, c.name)
	return nil
}

func (api *fakeNetDocker) ContainerList(_ context.Context, _ container.ListOptions) ([]container.Summary, error) {
	api.mu.Lock()
	defer api.mu.Unlock()
	var list []container.Summary
	for _, c := range api.containers {
		list = append(list, container.Summary{ID: c.id, Names: []string{"/" + c.name}})
	}
	return list, nil
}

func (api *fakeNetDocker) ContainerExecCreate(_ context.Context, containerID string, options container.ExecOptions) (container.ExecCreateResponse, error) {
	api.mu.Lock()
	defer api.mu.Unlock()
	c := api.byNameOrID(containerID)
	if c == nil {
		return container.ExecCreateResponse{}, errdefs.NotFound(errors.New("not found"))
	}
	api.execCalls = append(api.execCalls, append([]string(nil), options.Cmd...))
	execID := containerID + "|" + strings.Join(options.Cmd, " ")
	if len(options.Cmd) == 3 && options.Cmd[0] == "kill" && options.Cmd[1] == "-HUP" {
		// Simulate netguard.py reloading policy.json on SIGHUP.
		if policyJSON, ok := c.files[netguardPolicyPath]; ok {
			if idx := strings.Index(policyJSON, `"hash": "`); idx >= 0 {
				rest := policyJSON[idx+len(`"hash": "`):]
				if end := strings.Index(rest, `"`); end >= 0 {
					c.files[netguardReadyPath] = rest[:end]
				}
			}
		}
		api.execOutputs[execID] = ""
	} else if len(options.Cmd) == 2 && options.Cmd[0] == "cat" {
		api.execOutputs[execID] = c.files[options.Cmd[1]]
	}
	return container.ExecCreateResponse{ID: execID}, nil
}

func (api *fakeNetDocker) ContainerExecAttach(_ context.Context, execID string, _ container.ExecAttachOptions) (typesHijackedResponse, error) {
	api.mu.Lock()
	stdout := api.execOutputs[execID]
	api.mu.Unlock()

	var frame bytes.Buffer
	if len(stdout) > 0 {
		var hdr [8]byte
		hdr[0] = 1 // stdout stream
		binary.BigEndian.PutUint32(hdr[4:8], uint32(len(stdout)))
		frame.Write(hdr[:])
		frame.WriteString(stdout)
	}
	clientConn, serverConn := net.Pipe()
	go func() {
		_, _ = serverConn.Write(frame.Bytes())
		_ = serverConn.Close()
	}()
	return types.HijackedResponse{Conn: clientConn, Reader: bufio.NewReader(clientConn)}, nil
}

func (api *fakeNetDocker) ContainerExecInspect(_ context.Context, _ string) (container.ExecInspect, error) {
	return container.ExecInspect{Running: false, ExitCode: 0}, nil
}

func (api *fakeNetDocker) CopyToContainer(_ context.Context, containerID, destPath string, content io.Reader, _ container.CopyToContainerOptions) error {
	api.mu.Lock()
	defer api.mu.Unlock()
	c := api.byNameOrID(containerID)
	if c == nil {
		return errdefs.NotFound(errors.New("not found"))
	}
	tr := tar.NewReader(content)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeReg {
			data, err := io.ReadAll(tr)
			if err != nil {
				return err
			}
			fullPath := strings.TrimRight(destPath, "/") + "/" + strings.TrimLeft(hdr.Name, "/")
			c.files[fullPath] = string(data)
		}
	}
	return nil
}

func (api *fakeNetDocker) Close() error { return nil }

func TestContainerManagerNetworkAllowlistLifecycle(t *testing.T) {
	docker := newFakeNetDocker()
	manager := &ContainerManager{
		config: &config.ContainerConfig{
			Image:           "cairn-worker:test",
			NetworkMode:     "host",
			CompletedAction: config.CompletedRemove,
			CapAdd:          []string{"NET_RAW", "NET_ADMIN"},
		},
		instanceID:        "inst1",
		api:               docker,
		guardReadyTimeout: 2 * time.Second,
		guardPollInterval: 10 * time.Millisecond,
		locks:             map[string]*sync.Mutex{},
	}

	policy1 := &NetworkPolicy{
		Enabled:   true,
		Allowlist: []string{"10.0.0.5", "2001:db8::/32", "target.example.com"},
	}
	workerName, err := manager.EnsureRunning("proj_001", policy1)
	if err != nil {
		t.Fatalf("EnsureRunning with allowlist failed: %v", err)
	}
	guardName := manager.GuardContainerName("proj_001")

	guard := docker.containers[guardName]
	worker := docker.containers[workerName]
	if guard == nil || worker == nil {
		t.Fatalf("expected both guard and worker containers, got guard=%v worker=%v", guard, worker)
	}
	// Guard must not use host networking when host mode is configured.
	if guard.hostConfig.NetworkMode != "bridge" {
		t.Fatalf("guard NetworkMode = %q, want bridge", guard.hostConfig.NetworkMode)
	}
	if guard.config.User != "0:0" {
		t.Fatalf("guard User = %q, want 0:0", guard.config.User)
	}
	assertSliceEqual(t, "guard CapAdd", guard.hostConfig.CapAdd, []string{"NET_ADMIN"})
	if guard.files[netguardScriptPath] == "" || guard.files[netguardPolicyPath] == "" {
		t.Fatalf("expected guard script and policy files to be copied")
	}

	// Worker must share guard's network namespace and drop NET_ADMIN.
	if worker.hostConfig.NetworkMode != container.NetworkMode("container:"+guard.id) {
		t.Fatalf("worker NetworkMode = %q, want container:%s", worker.hostConfig.NetworkMode, guard.id)
	}
	assertSliceEqual(t, "worker CapAdd", worker.hostConfig.CapAdd, []string{"NET_RAW"})
	assertSliceEqual(t, "worker CapDrop", worker.hostConfig.CapDrop, []string{"NET_ADMIN"})

	// Updating allowlist entries should live-reload guard without recreating worker.
	initialWorkerID := worker.id
	policy2 := &NetworkPolicy{
		Enabled:   true,
		Allowlist: []string{"10.0.0.5", "*.extra.example.com"},
	}
	if _, err := manager.EnsureRunning("proj_001", policy2); err != nil {
		t.Fatalf("EnsureRunning after policy update failed: %v", err)
	}
	if docker.containers[workerName].id != initialWorkerID {
		t.Fatalf("worker container should not be recreated on policy live-reload")
	}
	if !strings.Contains(docker.containers[guardName].files[netguardPolicyPath], "*.extra.example.com") {
		t.Fatalf("expected updated policy in guard container")
	}

	// Disabling allowlist should recreate worker on original host network and remove guard.
	if _, err := manager.EnsureRunning("proj_001", nil); err != nil {
		t.Fatalf("EnsureRunning after disabling allowlist failed: %v", err)
	}
	if docker.containers[guardName] != nil {
		t.Fatalf("expected guard container to be removed when allowlist disabled")
	}
	if docker.containers[workerName].hostConfig.NetworkMode != "host" {
		t.Fatalf("expected worker NetworkMode to return to host, got %q", docker.containers[workerName].hostConfig.NetworkMode)
	}

	// Re-enable and verify CleanupCompleted removes both worker and guard.
	if _, err := manager.EnsureRunning("proj_001", policy1); err != nil {
		t.Fatalf("EnsureRunning re-enable failed: %v", err)
	}
	if !manager.CleanupCompleted("proj_001") {
		t.Fatalf("CleanupCompleted failed")
	}
	if len(docker.containers) != 0 {
		t.Fatalf("expected all containers removed, remaining=%d", len(docker.containers))
	}
}

func TestNetguardPythonHelpers(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available on host")
	}
	script := `
import importlib.util, socket, struct, sys

spec = importlib.util.spec_from_file_location("netguard", "netguard.py")
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)

# Domain matching
assert mod.domain_matches("example.com", {"example.com"}, [".sub.org"])
assert mod.domain_matches("EXAMPLE.COM.", {"example.com"}, [".sub.org"])
assert mod.domain_matches("a.sub.org", {"example.com"}, [".sub.org"])
assert mod.domain_matches("a.b.sub.org", {"example.com"}, [".sub.org"])
assert not mod.domain_matches("sub.org", {"example.com"}, [".sub.org"])
assert not mod.domain_matches("evil.com", {"example.com"}, [".sub.org"])

# Query build & parse & REFUSED response
q = mod.build_dns_query("blocked.example.net", 1)
qname, qtype, qclass, qend = mod.parse_dns_question(q)
assert qname == "blocked.example.net" and qtype == 1 and qclass == 1
refused = mod.build_refused_response(q, qend)
flags = struct.unpack("!H", refused[2:4])[0]
assert (flags & 0x8000) != 0 and (flags & 0x000F) == 5

# A + AAAA extraction
ans_a = b"\xc0\x0c" + struct.pack("!HHIH", 1, 1, 60, 4) + socket.inet_aton("203.0.113.7")
ans_aaaa = b"\xc0\x0c" + struct.pack("!HHIH", 28, 1, 60, 16) + socket.inet_pton(socket.AF_INET6, "2001:db8::42")
resp_hdr = q[:2] + struct.pack("!HHHHH", 0x8180, 1, 2, 0, 0)
resp = resp_hdr + q[12:qend] + ans_a + ans_aaaa
v4, v6 = mod.extract_dns_ips(resp)
assert v4 == ["203.0.113.7"], v4
assert v6 == ["2001:db8::42"], v6
print("OK")
`
	cmd := exec.Command(python, "-c", script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python netguard helper test failed: %v\n%s", err, string(out))
	}
}

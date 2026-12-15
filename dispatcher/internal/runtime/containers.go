package runtime

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/Indexyz/Cairn/dispatcher/internal/config"
	"github.com/Indexyz/Cairn/dispatcher/internal/logging"
)

var containerLog = logging.New("cairn.dispatcher.runtime.containers")

const containerPrefix = "cairn-dispatch-"

// ContainerManager runs one container per project.
type ContainerManager struct {
	config     *config.ContainerConfig
	instanceID string
	api        dockerAPI

	guardReadyTimeout time.Duration
	guardPollInterval time.Duration

	locksMu sync.Mutex
	locks   map[string]*sync.Mutex

	idsMu        sync.RWMutex
	containerIDs map[string]string
}

// NewContainerManager connects to the local Docker daemon.
func NewContainerManager(containerConfig *config.ContainerConfig, instanceID string) (*ContainerManager, error) {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, err
	}
	return &ContainerManager{
		config:            containerConfig,
		instanceID:        instanceID,
		api:               cli,
		guardReadyTimeout: 15 * time.Second,
		guardPollInterval: 100 * time.Millisecond,
		locks:             map[string]*sync.Mutex{},
		containerIDs:      map[string]string{},
	}, nil
}

func (manager *ContainerManager) cacheContainerID(name, id string) {
	if id == "" {
		return
	}
	manager.idsMu.Lock()
	if manager.containerIDs == nil {
		manager.containerIDs = map[string]string{}
	}
	manager.containerIDs[name] = id
	manager.idsMu.Unlock()
}

func (manager *ContainerManager) cachedContainerID(name string) string {
	manager.idsMu.RLock()
	id := manager.containerIDs[name]
	manager.idsMu.RUnlock()
	return id
}

func (manager *ContainerManager) evictContainerID(name string) {
	manager.idsMu.Lock()
	delete(manager.containerIDs, name)
	manager.idsMu.Unlock()
}

// Close releases the Docker client.
func (manager *ContainerManager) Close() { _ = manager.api.Close() }

// workspaceDir is the agent working directory baked into the worker image.
const workspaceDir = "/home/kali/workspace"

// WorkspacePath is the in-container working directory.
func (*ContainerManager) WorkspacePath(string) string { return workspaceDir }

// ContainerName is instance scoped so dispatchers on one host never collide.
func (manager *ContainerManager) ContainerName(projectID string) string {
	sanitized := strings.ReplaceAll(projectID, "/", "-")
	if manager.instanceID != "" {
		return containerPrefix + manager.instanceID + "-" + sanitized
	}
	return containerPrefix + sanitized
}

// GuardContainerName is the network-guard sidecar name for a project.
func (manager *ContainerManager) GuardContainerName(projectID string) string {
	sanitized := strings.ReplaceAll(projectID, "/", "-")
	if manager.instanceID != "" {
		return netguardPrefix + manager.instanceID + "-" + sanitized
	}
	return netguardPrefix + sanitized
}

// EnsureRunning creates or starts the project container, enforcing policy when enabled.
func (manager *ContainerManager) EnsureRunning(projectID string, policy *NetworkPolicy) (string, error) {
	name := manager.ContainerName(projectID)
	lock := manager.lock(name)
	lock.Lock()
	defer lock.Unlock()
	return manager.ensureRunningLocked(projectID, name, policy)
}

func (manager *ContainerManager) ensureRunningLocked(projectID, name string, policy *NetworkPolicy) (string, error) {
	parsed := ParseNetworkPolicy(policy)
	inspect, exists, err := manager.inspectContainer(name)
	if err != nil {
		return "", err
	}

	if exists {
		existingEnabled := inspect.Config != nil && inspect.Config.Labels[labelPolicyEnabled] == "true"
		if existingEnabled != parsed.Enabled {
			containerLog.Infof("recreating container due to network allowlist toggle project=%s container=%s enabled=%t", projectID, name, parsed.Enabled)
			if err := manager.forceRemove(name); err != nil {
				return "", err
			}
			_ = manager.forceRemove(manager.GuardContainerName(projectID))
			exists = false
		} else if parsed.Enabled {
			guardID, recreated, guardErr := manager.ensureGuardRunning(projectID, parsed)
			if guardErr != nil {
				return "", guardErr
			}
			expectedNetMode := container.NetworkMode("container:" + guardID)
			currentNetMode := container.NetworkMode("")
			if inspect.HostConfig != nil {
				currentNetMode = inspect.HostConfig.NetworkMode
			}
			if recreated || (currentNetMode != expectedNetMode && currentNetMode != container.NetworkMode("container:"+manager.GuardContainerName(projectID))) {
				containerLog.Infof("recreating worker container to attach to network guard project=%s container=%s", projectID, name)
				if err := manager.forceRemove(name); err != nil {
					return "", err
				}
				exists = false
			} else {
				state := inspect.State.Status
				if state == "running" {
					containerLog.Debugf("container already running project=%s container=%s", projectID, name)
					return name, nil
				}
				containerLog.Infof("starting existing container project=%s container=%s state=%s", projectID, name, state)
				if err := manager.startExisting(name); err != nil {
					return "", err
				}
				return name, nil
			}
		} else {
			state := inspect.State.Status
			if state == "running" {
				containerLog.Debugf("container already running project=%s container=%s", projectID, name)
				return name, nil
			}
			containerLog.Infof("starting existing container project=%s container=%s state=%s", projectID, name, state)
			if err := manager.startExisting(name); err != nil {
				return "", err
			}
			return name, nil
		}
	}

	hostConfig := &container.HostConfig{}
	labels := map[string]string{
		labelRole:          "worker",
		labelProjectID:     projectID,
		labelPolicyEnabled: "false",
	}
	if parsed.Enabled {
		guardID, _, guardErr := manager.ensureGuardRunning(projectID, parsed)
		if guardErr != nil {
			return "", guardErr
		}
		hostConfig.NetworkMode = container.NetworkMode("container:" + guardID)
		if caps := filterOutCap(manager.config.CapAdd, "NET_ADMIN"); len(caps) > 0 {
			hostConfig.CapAdd = caps
		}
		hostConfig.CapDrop = []string{"NET_ADMIN"}
		labels[labelPolicyEnabled] = "true"
		labels[labelPolicyHash] = parsed.Hash
	} else {
		if manager.config.NetworkMode != "" {
			hostConfig.NetworkMode = container.NetworkMode(manager.config.NetworkMode)
		}
		if len(manager.config.CapAdd) > 0 {
			hostConfig.CapAdd = manager.config.CapAdd
		}
	}

	containerLog.Infof("creating container project=%s container=%s image=%s platform=%s allowlist=%t", projectID, name, manager.config.Image, platformLabel(manager.config.Platform), parsed.Enabled)
	platform := manager.targetPlatform()
	created, err := manager.api.ContainerCreate(context.Background(), &container.Config{
		Image:  manager.config.Image,
		Cmd:    []string{"sleep", "infinity"},
		Labels: labels,
	}, hostConfig, &network.NetworkingConfig{}, platform, name)
	if err == nil {
		containerLog.Infof("created container project=%s container=%s", projectID, name)
		if startErr := manager.api.ContainerStart(context.Background(), name, container.StartOptions{}); startErr != nil {
			return "", startErr
		}
		manager.cacheContainerID(name, created.ID)
		return name, nil
	}
	if !isNameConflict(err) {
		return "", fmt.Errorf("failed to create container %s: %w", name, err)
	}

	containerLog.Infof("container name conflict, reusing existing container project=%s container=%s", projectID, name)
	state, inspectErr := manager.InspectState(name)
	if inspectErr != nil {
		return "", inspectErr
	}
	if state != nil && *state == "running" {
		return name, nil
	}
	if state != nil {
		containerLog.Infof("starting conflicted existing container project=%s container=%s state=%s", projectID, name, *state)
		if startErr := manager.startExisting(name); startErr != nil {
			return "", startErr
		}
		return name, nil
	}
	return "", fmt.Errorf("failed to create container %s", name)
}

func (manager *ContainerManager) targetPlatform() *ocispec.Platform {
	if manager.config.Platform == nil || *manager.config.Platform == "" {
		return nil
	}
	platform := &ocispec.Platform{OS: "linux", Architecture: *manager.config.Platform}
	if parts := strings.SplitN(*manager.config.Platform, "/", 2); len(parts) == 2 {
		platform.OS, platform.Architecture = parts[0], parts[1]
	}
	return platform
}

func (manager *ContainerManager) guardNetworkMode() container.NetworkMode {
	mode := strings.TrimSpace(manager.config.NetworkMode)
	if mode == "" || strings.EqualFold(mode, "host") {
		return "bridge"
	}
	return container.NetworkMode(mode)
}

func (manager *ContainerManager) ensureGuardRunning(projectID string, parsed ParsedNetworkPolicy) (string, bool, error) {
	guardName := manager.GuardContainerName(projectID)
	payload, err := parsed.MarshalJSONPayload()
	if err != nil {
		return "", false, fmt.Errorf("marshal network policy: %w", err)
	}

	inspect, exists, err := manager.inspectContainer(guardName)
	if err != nil {
		return "", false, err
	}
	if exists {
		if inspect.State != nil && inspect.State.Status == "running" {
			currentHash, readErr := manager.readGuardReadyHash(guardName)
			if readErr == nil && currentHash == parsed.Hash {
				return inspect.ID, false, nil
			}
			containerLog.Infof("reloading network guard policy project=%s guard=%s", projectID, guardName)
			if err := manager.WriteTextFile(guardName, netguardPolicyPath, payload); err == nil {
				if err := manager.signalGuardReload(guardName); err == nil {
					if err := manager.waitForGuardReady(guardName, parsed.Hash); err == nil {
						return inspect.ID, false, nil
					}
				}
			}
			containerLog.Warnf("network guard live reload failed, recreating project=%s guard=%s", projectID, guardName)
			if err := manager.forceRemove(guardName); err != nil {
				return "", false, err
			}
		} else {
			containerLog.Infof("starting stopped network guard project=%s guard=%s", projectID, guardName)
			if err := manager.WriteTextFile(guardName, netguardPolicyPath, payload); err == nil {
				if err := manager.startExisting(guardName); err == nil {
					if err := manager.waitForGuardReady(guardName, parsed.Hash); err == nil {
						return inspect.ID, false, nil
					}
				}
			}
			containerLog.Warnf("failed to reuse stopped network guard, recreating project=%s guard=%s", projectID, guardName)
			if err := manager.forceRemove(guardName); err != nil {
				return "", false, err
			}
		}
	}

	containerLog.Infof("creating network guard container project=%s guard=%s network=%s ipv4=%d ipv6=%d domains=%d",
		projectID, guardName, manager.guardNetworkMode(), len(parsed.IPv4), len(parsed.IPv6), len(parsed.Domains))
	created, err := manager.api.ContainerCreate(context.Background(), &container.Config{
		Image: manager.config.Image,
		User:  "0:0",
		Cmd:   []string{"python3", netguardScriptPath, netguardPolicyPath},
		Labels: map[string]string{
			labelRole:       "netguard",
			labelProjectID:  projectID,
			labelPolicyHash: parsed.Hash,
		},
	}, &container.HostConfig{
		NetworkMode: manager.guardNetworkMode(),
		CapAdd:      []string{"NET_ADMIN"},
	}, &network.NetworkingConfig{}, manager.targetPlatform(), guardName)
	if err != nil {
		return "", false, fmt.Errorf("failed to create network guard %s: %w", guardName, err)
	}
	if err := manager.copyTextFileToID(created.ID, netguardScriptPath, netguardScript); err != nil {
		_ = manager.forceRemove(guardName)
		return "", false, fmt.Errorf("failed to write netguard script: %w", err)
	}
	if err := manager.copyTextFileToID(created.ID, netguardPolicyPath, payload); err != nil {
		_ = manager.forceRemove(guardName)
		return "", false, fmt.Errorf("failed to write netguard policy: %w", err)
	}
	if err := manager.api.ContainerStart(context.Background(), guardName, container.StartOptions{}); err != nil {
		_ = manager.forceRemove(guardName)
		return "", false, fmt.Errorf("failed to start network guard %s: %w", guardName, err)
	}
	if err := manager.waitForGuardReady(guardName, parsed.Hash); err != nil {
		_ = manager.forceRemove(guardName)
		return "", false, fmt.Errorf("network guard %s failed to initialize: %w", guardName, err)
	}
	return created.ID, true, nil
}

func (manager *ContainerManager) readGuardReadyHash(guardName string) (string, error) {
	result, err := manager.execSimple(guardName, []string{"cat", netguardReadyPath}, 5*time.Second)
	if err != nil {
		return "", err
	}
	if result.ReturnCode != 0 {
		return "", fmt.Errorf("guard ready file unavailable (code %d)", result.ReturnCode)
	}
	return strings.TrimSpace(result.Stdout), nil
}

func (manager *ContainerManager) signalGuardReload(guardName string) error {
	result, err := manager.execSimple(guardName, []string{"kill", "-HUP", "1"}, 5*time.Second)
	if err != nil {
		return err
	}
	if result.ReturnCode != 0 {
		return fmt.Errorf("kill -HUP 1 failed (code %d): %s", result.ReturnCode, strings.TrimSpace(result.Stderr))
	}
	return nil
}

func (manager *ContainerManager) waitForGuardReady(guardName, wantHash string) error {
	timeout := manager.guardReadyTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	poll := manager.guardPollInterval
	if poll <= 0 {
		poll = 100 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	for {
		state, err := manager.InspectState(guardName)
		if err != nil {
			return err
		}
		if state == nil {
			return fmt.Errorf("network guard container disappeared")
		}
		if *state != "running" {
			return fmt.Errorf("network guard exited prematurely (state=%s)", *state)
		}
		gotHash, readErr := manager.readGuardReadyHash(guardName)
		if readErr == nil && gotHash == wantHash {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for network guard readiness (last_err=%v)", readErr)
		}
		time.Sleep(poll)
	}
}

func (manager *ContainerManager) execSimple(containerName string, command []string, timeout time.Duration) (ProcessResult, error) {
	inspect, err := manager.api.ContainerInspect(context.Background(), containerName)
	if err != nil {
		return ProcessResult{}, err
	}
	proc := NewManagedProcess(manager.api, inspect.ID, containerName, command, nil)
	if err := proc.Start(); err != nil {
		return ProcessResult{}, err
	}
	return proc.Communicate(timeout), nil
}

func (manager *ContainerManager) inspectContainer(name string) (container.InspectResponse, bool, error) {
	inspect, err := manager.api.ContainerInspect(context.Background(), name)
	if err != nil {
		if errdefs.IsNotFound(err) {
			manager.evictContainerID(name)
			return container.InspectResponse{}, false, nil
		}
		return container.InspectResponse{}, false, fmt.Errorf("failed to inspect container %s: %w", name, err)
	}
	manager.cacheContainerID(name, inspect.ID)
	return inspect, true, nil
}

func (manager *ContainerManager) forceRemove(name string) error {
	manager.evictContainerID(name)
	err := manager.api.ContainerRemove(context.Background(), name, container.RemoveOptions{Force: true})
	if err != nil && !errdefs.IsNotFound(err) {
		return err
	}
	return nil
}

func (manager *ContainerManager) copyTextFileToID(containerID, target, content string) error {
	parts, err := splitContainerFilePath(target)
	if err != nil {
		return err
	}
	// Copy into the deepest existing parent directory so Docker never extracts
	// root-owned directory headers over existing directories such as /home/kali.
	for split := len(parts) - 1; split >= 0; split-- {
		archivePath, payload, err := textFileArchiveAt(parts, split, content)
		if err != nil {
			return err
		}
		err = manager.api.CopyToContainer(context.Background(), containerID, archivePath, bytes.NewReader(payload), container.CopyToContainerOptions{})
		if err == nil {
			return nil
		}
		if !errdefs.IsNotFound(err) || split == 0 {
			return fmt.Errorf("failed to write container file %s: %w", target, err)
		}
	}
	return fmt.Errorf("failed to write container file %s", target)
}

// InspectState returns the container state, or nil when it does not exist.
func (manager *ContainerManager) InspectState(name string) (*string, error) {
	inspect, err := manager.api.ContainerInspect(context.Background(), name)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to inspect container %s: %w", name, err)
	}
	state := inspect.State.Status
	return &state, nil
}

// CleanupCompleted removes or stops the container (and any network guard), per configuration.
func (manager *ContainerManager) CleanupCompleted(projectID string) bool {
	okWorker := manager.cleanupCompletedNamed(projectID, manager.ContainerName(projectID))
	okGuard := manager.cleanupCompletedNamed(projectID, manager.GuardContainerName(projectID))
	return okWorker && okGuard
}

func (manager *ContainerManager) cleanupCompletedNamed(projectID, name string) bool {
	state, err := manager.InspectState(name)
	if err != nil || state == nil {
		return err == nil
	}
	if manager.config.CompletedAction == config.CompletedRemove {
		containerLog.Infof("removing completed project container project=%s container=%s", projectID, name)
		manager.evictContainerID(name)
		if err := manager.api.ContainerRemove(context.Background(), name, container.RemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
			containerLog.Warnf("failed to remove container=%s error=%s", name, err)
			return false
		}
		after, err := manager.InspectState(name)
		return err == nil && after == nil
	}
	if *state == "running" {
		containerLog.Infof("stopping completed project container project=%s container=%s", projectID, name)
		if err := manager.stop(name); err != nil {
			return false
		}
		after, err := manager.InspectState(name)
		return err == nil && (after == nil || *after != "running")
	}
	return true
}

// CleanupStopped stops a running container and any network guard sidecar.
func (manager *ContainerManager) CleanupStopped(projectID string) bool {
	okWorker := manager.cleanupStoppedNamed(projectID, manager.ContainerName(projectID))
	okGuard := manager.cleanupStoppedNamed(projectID, manager.GuardContainerName(projectID))
	return okWorker && okGuard
}

func (manager *ContainerManager) cleanupStoppedNamed(projectID, name string) bool {
	state, err := manager.InspectState(name)
	if err != nil || state == nil || *state != "running" {
		return err == nil
	}
	containerLog.Infof("stopping stopped project container project=%s container=%s", projectID, name)
	if err := manager.stop(name); err != nil {
		return false
	}
	after, err := manager.InspectState(name)
	return err == nil && (after == nil || *after != "running")
}

// CleanupOrphan removes a leftover container by name (and its companion guard if present).
func (manager *ContainerManager) CleanupOrphan(name string) bool {
	ok := manager.cleanupOrphanNamed(name)
	if strings.HasPrefix(name, containerPrefix) {
		guardName := netguardPrefix + strings.TrimPrefix(name, containerPrefix)
		ok = manager.cleanupOrphanNamed(guardName) && ok
	}
	return ok
}

func (manager *ContainerManager) cleanupOrphanNamed(name string) bool {
	state, err := manager.InspectState(name)
	if err != nil || state == nil {
		return err == nil
	}
	containerLog.Infof("removing orphan project container container=%s state=%s", name, *state)
	manager.evictContainerID(name)
	if err := manager.api.ContainerRemove(context.Background(), name, container.RemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
		containerLog.Warnf("failed to remove orphan container=%s error=%s", name, err)
		return false
	}
	after, err := manager.InspectState(name)
	return err == nil && after == nil
}

// ManagedContainerNames lists every cairn container on the host.
func (manager *ContainerManager) ManagedContainerNames() []string {
	containers, err := manager.api.ContainerList(context.Background(), container.ListOptions{All: true})
	if err != nil {
		containerLog.Warnf("failed to list managed containers error=%s", err)
		return nil
	}
	names := make([]string, 0, len(containers))
	for _, item := range containers {
		for _, name := range item.Names {
			trimmed := strings.TrimPrefix(name, "/")
			if strings.HasPrefix(trimmed, containerPrefix) {
				names = append(names, trimmed)
			}
		}
	}
	sort.Strings(names)
	return names
}

// NeedsCompletedCleanup reports whether completed cleanup has work to do.
func (manager *ContainerManager) NeedsCompletedCleanup(projectID string) bool {
	return manager.needsCompletedCleanupNamed(manager.ContainerName(projectID)) ||
		manager.needsCompletedCleanupNamed(manager.GuardContainerName(projectID))
}

func (manager *ContainerManager) needsCompletedCleanupNamed(name string) bool {
	state, err := manager.InspectState(name)
	if err != nil || state == nil {
		return false
	}
	if manager.config.CompletedAction == config.CompletedRemove {
		return true
	}
	return *state == "running"
}

// NeedsOrphanCleanup reports whether the orphan container still exists.
func (manager *ContainerManager) NeedsOrphanCleanup(name string) bool {
	state, err := manager.InspectState(name)
	return err == nil && state != nil
}

// NeedsStoppedCleanup reports whether the stopped container still runs.
func (manager *ContainerManager) NeedsStoppedCleanup(projectID string) bool {
	return manager.needsStoppedCleanupNamed(manager.ContainerName(projectID)) ||
		manager.needsStoppedCleanupNamed(manager.GuardContainerName(projectID))
}

func (manager *ContainerManager) needsStoppedCleanupNamed(name string) bool {
	state, err := manager.InspectState(name)
	return err == nil && state != nil && *state == "running"
}

// BuildExecProcess wraps the command in the timeout coreutil.
func (manager *ContainerManager) BuildExecProcess(containerName string, env map[string]string, command []string, timeoutSeconds int, killAfterSeconds int) (ExecProcess, error) {
	containerID := manager.cachedContainerID(containerName)
	if containerID == "" {
		inspect, err := manager.api.ContainerInspect(context.Background(), containerName)
		if err != nil {
			return nil, fmt.Errorf("container not found: %s", containerName)
		}
		containerID = inspect.ID
		manager.cacheContainerID(containerName, containerID)
	}
	argv := []string{}
	if timeoutSeconds > 0 {
		if killAfterSeconds <= 0 {
			killAfterSeconds = 5
		}
		argv = append(argv, "timeout", "-k", fmt.Sprintf("%ds", killAfterSeconds), fmt.Sprintf("%ds", timeoutSeconds))
	}
	argv = append(argv, command...)
	return NewManagedProcess(manager.api, containerID, containerName, argv, env), nil
}

// WriteTextFile copies content into the container through a tar archive.
func (manager *ContainerManager) WriteTextFile(containerName, target, content string) error {
	containerID := manager.cachedContainerID(containerName)
	if containerID == "" {
		inspect, err := manager.api.ContainerInspect(context.Background(), containerName)
		if err != nil {
			return fmt.Errorf("container not found: %s", containerName)
		}
		containerID = inspect.ID
		manager.cacheContainerID(containerName, containerID)
	}
	if err := manager.copyTextFileToID(containerID, target, content); err != nil {
		manager.evictContainerID(containerName)
		return err
	}
	return nil
}

func (manager *ContainerManager) startExisting(name string) error {
	if err := manager.api.ContainerStart(context.Background(), name, container.StartOptions{}); err != nil {
		state, inspectErr := manager.InspectState(name)
		if inspectErr == nil && state != nil && *state == "running" {
			return nil
		}
		return fmt.Errorf("failed to start container %s: %w", name, err)
	}
	return nil
}

func (manager *ContainerManager) stop(name string) error {
	timeout := 1
	err := manager.api.ContainerStop(context.Background(), name, container.StopOptions{Timeout: &timeout})
	if err != nil && !errdefs.IsNotFound(err) {
		containerLog.Warnf("failed to stop container=%s error=%s", name, err)
		return err
	}
	return nil
}

func (manager *ContainerManager) lock(name string) *sync.Mutex {
	manager.locksMu.Lock()
	defer manager.locksMu.Unlock()
	lock, ok := manager.locks[name]
	if !ok {
		lock = &sync.Mutex{}
		manager.locks[name] = lock
	}
	return lock
}

func isNameConflict(err error) bool {
	if errdefs.IsConflict(err) {
		return true
	}
	return strings.Contains(err.Error(), "is already in use")
}

func platformLabel(platform *string) string {
	if platform == nil || *platform == "" {
		return "auto"
	}
	return *platform
}

func splitContainerFilePath(target string) ([]string, error) {
	clean := path.Clean(target)
	if !path.IsAbs(clean) || clean == "/" {
		return nil, fmt.Errorf("container file path must be absolute: %s", target)
	}
	parts := strings.Split(strings.TrimPrefix(clean, "/"), "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return nil, fmt.Errorf("invalid container file path: %s", target)
		}
	}
	return parts, nil
}

func textFileArchiveAt(parts []string, split int, content string) (string, []byte, error) {
	archivePath := "/"
	if split > 0 {
		archivePath = "/" + strings.Join(parts[:split], "/")
	}
	archiveParts := parts[split:]
	now := time.Now()

	var buffer bytes.Buffer
	writer := tar.NewWriter(&buffer)
	parent := ""
	for _, part := range archiveParts[:len(archiveParts)-1] {
		if parent == "" {
			parent = part
		} else {
			parent = parent + "/" + part
		}
		if err := writer.WriteHeader(&tar.Header{Name: parent, Typeflag: tar.TypeDir, Mode: 0o755, ModTime: now}); err != nil {
			return "", nil, err
		}
	}
	payload := []byte(content)
	name := strings.Join(archiveParts, "/")
	if err := writer.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(payload)), ModTime: now}); err != nil {
		return "", nil, err
	}
	if _, err := writer.Write(payload); err != nil {
		return "", nil, err
	}
	if err := writer.Close(); err != nil {
		return "", nil, err
	}
	return archivePath, buffer.Bytes(), nil
}

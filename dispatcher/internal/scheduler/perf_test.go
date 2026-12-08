package scheduler

import (
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/Indexyz/Cairn/dispatcher/internal/protocol"
	"github.com/Indexyz/Cairn/dispatcher/internal/runtime"
)

type countingBackend struct {
	inspectCalls atomic.Int64
}

func (*countingBackend) Close()                                                              {}
func (*countingBackend) WorkspacePath(id string) string                                      { return "/tmp/" + id }
func (*countingBackend) ContainerName(id string) string                                      { return "c-" + id }
func (*countingBackend) EnsureRunning(id string, _ *runtime.NetworkPolicy) (string, error)   { return "c-" + id, nil }
func (*countingBackend) BuildExecProcess(string, map[string]string, []string, int, int) (runtime.ExecProcess, error) {
	return nil, nil
}
func (*countingBackend) WriteTextFile(string, string, string) error { return nil }
func (b *countingBackend) NeedsCompletedCleanup(string) bool        { b.inspectCalls.Add(1); return false }
func (b *countingBackend) NeedsStoppedCleanup(string) bool          { b.inspectCalls.Add(1); return false }
func (*countingBackend) CleanupCompleted(string) bool               { return true }
func (*countingBackend) CleanupStopped(string) bool                 { return true }
func (*countingBackend) ManagedContainerNames() []string            { return nil }

func TestQueueContainerCleanupsSkipsAlreadyCleanedProjects(t *testing.T) {
	loop := testLoop(t)
	backend := &countingBackend{}
	loop.backend = backend

	summaries := make([]protocol.ProjectSummary, 0, 100)
	for i := 0; i < 100; i++ {
		summaries = append(summaries, summary(fmt.Sprintf("proj_%03d", i), "completed"))
	}

	loop.queueContainerCleanups(summaries)
	if got := backend.inspectCalls.Load(); got != 100 {
		t.Fatalf("first tick inspect calls = %d, want 100", got)
	}

	// Subsequent ticks must not re-inspect already cleaned projects.
	for tick := 0; tick < 10; tick++ {
		loop.queueContainerCleanups(summaries)
	}
	if got := backend.inspectCalls.Load(); got != 100 {
		t.Fatalf("after 10 ticks inspect calls = %d, want 100", got)
	}
}

func TestCanSkipProjectFetch(t *testing.T) {
	loop := testLoop(t)
	loop.reasonCheckpoints["proj_idle"] = ReasonCheckpoint{FactCount: 5, HintCount: 2, OpenIntentCount: 1}

	idle := protocol.ProjectSummary{
		ProjectMeta:          protocol.ProjectMeta{ID: "proj_idle", Status: "active"},
		FactCount:            5,
		HintCount:            2,
		WorkingIntentCount:   1,
		UnclaimedIntentCount: 0,
	}
	if !loop.canSkipProjectFetch(&idle) {
		t.Fatal("unchanged idle project should be skippable")
	}

	// Unclaimed intent must NOT be skipped.
	withUnclaimed := idle
	withUnclaimed.UnclaimedIntentCount = 1
	if loop.canSkipProjectFetch(&withUnclaimed) {
		t.Fatal("project with unclaimed intent must not be skipped")
	}

	// New fact must NOT be skipped.
	withNewFact := idle
	withNewFact.FactCount = 6
	if loop.canSkipProjectFetch(&withNewFact) {
		t.Fatal("project with new fact must not be skipped")
	}

	// Open intents drained to 0 must NOT be skipped.
	drained := idle
	drained.WorkingIntentCount = 0
	if loop.canSkipProjectFetch(&drained) {
		t.Fatal("project whose open intents drained must not be skipped")
	}

	// Initial project (2 facts) must NOT be skipped.
	initial := protocol.ProjectSummary{
		ProjectMeta: protocol.ProjectMeta{ID: "proj_new", Status: "active"},
		FactCount:   2,
	}
	if loop.canSkipProjectFetch(&initial) {
		t.Fatal("initial project must not be skipped")
	}
}

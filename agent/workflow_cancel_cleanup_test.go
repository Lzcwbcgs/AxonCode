package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"axoncode/workflow"
)

func TestWorkflowJournal_CancelAfterRunBeforeDiscard(t *testing.T) {
	workflowTestHome(t)
	workspace := t.TempDir()
	script := &workflow.Script{
		Name:   "cancel-before-discard",
		Source: `export default async function main() { return "finished"; }`,
		Steps:  []workflow.ExpectedStep{{Label: "saved"}},
	}
	journal, _, persisted := openWorkflowJournal(workspace, script, nil)
	if !persisted {
		t.Fatal("journal was not persisted")
	}
	journal.Put(0, "saved")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var snapshotSeen bool
	got, err := runWorkflowWithProgress(ctx, ModelConfig{}, AgentMode_Auto, workspace, "", script, nil,
		func(text string) {
			if strings.Contains(text, "**\u25a0 ") {
				snapshotSeen = true
				cancel()
			}
		}, func(Event) {})
	if !snapshotSeen || !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %q, %v; snapshot=%v, want context.Canceled after snapshot", got, err, snapshotSeen)
	}
	reloaded, count, persisted := openWorkflowJournal(workspace, script, nil)
	if !persisted || count != 1 {
		t.Fatalf("journal after cancellation: persisted=%v, count=%d", persisted, count)
	}
	if value, ok := reloaded.Get(0); !ok || value != "saved" {
		t.Fatalf("saved checkpoint = %q, %v", value, ok)
	}
}

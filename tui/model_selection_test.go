package tui

import (
	"axoncode/agent"
	"strings"
	"testing"
)

func TestModelMenuUsesConfiguredSlots(t *testing.T) {
	m := model{width: 100, models: agent.ModelConfig{Pro: agent.ModelEntry{Model: "custom-pro"}}}
	m.restoreModelPin("auto")
	m.openModelModal()
	if opts := m.modelOptions(); len(opts) != 1 || opts[0] != "pro" || m.modelModalIdx != 0 || m.activeModelID != "custom-pro" {
		t.Fatalf("Pro only: %v, index %d", opts, m.modelModalIdx)
	}
	m.models.Flash.Model = "custom-flash"
	m.openModelModal()
	block := m.modelModalBlock()
	if m.modelModalIdx != 1 || !strings.Contains(block, "custom-flash") || !strings.Contains(block, "custom-pro") || strings.Contains(block, "auto") {
		t.Fatalf("unexpected model menu: %s", block)
	}
}

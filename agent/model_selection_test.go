package agent

import (
	"context"
	"strings"
	"testing"
)

func TestManualModelSelection(t *testing.T) {
	url := reclaimPlainSSE(t, "ok")
	cfg := ModelConfig{Flash: ModelEntry{Model: "custom-a", BaseURL: url}, Pro: ModelEntry{Model: "custom-b", BaseURL: url}}
	for _, tc := range []struct{ pin, want, id string }{
		{"", "flash", "custom-a"}, {"auto", "flash", "custom-a"}, {"flash", "flash", "custom-a"}, {"pro", "pro", "custom-b"},
	} {
		seen := 0
		history := []ChatMessage{{Role: "user", Content: strings.Repeat("深度分析", 200)}}
		for event := range StartStream(context.Background(), cfg, history, AgentMode_Auto, t.TempDir(), "", "", tc.pin, WorkingModeDefault) {
			switch m := event.(type) {
			case ModelSwitchMsg:
				seen++
				if m.Role != tc.want || m.ModelID != tc.id {
					t.Errorf("pin %q: got %+v", tc.pin, m)
				}
			case StreamErrMsg:
				t.Fatal(m.Err)
			case PrefixSnapshotMsg:
				if strings.Contains(m.ToolSpecsJSON, "SwitchModel") {
					t.Error("unexpected model switching tool")
				}
			}
		}
		if seen != 1 {
			t.Errorf("pin %q: got %d model events", tc.pin, seen)
		}
	}
	cfg.Flash = ModelEntry{}
	if role, entry := cfg.Selected("flash"); role != "pro" || entry != cfg.Pro {
		t.Fatal("missing fallback to configured Pro")
	}
}

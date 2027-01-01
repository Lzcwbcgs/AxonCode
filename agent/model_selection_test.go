package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"axoncode/workflow"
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

func TestWorkflowStepOverridesFlashSelection(t *testing.T) {
	home := workflowTestHome(t)
	_, err := workflow.Save(filepath.Join(home, ".axoncode", "workflows"), "explicit-pro",
		`export default async function main() { return await agent("review", {model:"pro"}); }`, false)
	if err != nil {
		t.Fatal(err)
	}

	// Record both the destination and the requested model ID.
	var mu sync.Mutex
	var calls []string
	endpoint := func(slot string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct{ Model string }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			mu.Lock()
			calls = append(calls, slot+"/"+req.Model)
			first := len(calls) == 1
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			if first {
				fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"wf1","function":{"name":"Workflow","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\n", `{"action":"run","name":"explicit-pro"}`)
			} else {
				fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`+"\n\n")
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	cfg := ModelConfig{
		Flash: ModelEntry{BaseURL: endpoint("flash"), Model: "parent"},
		Pro:   ModelEntry{BaseURL: endpoint("pro"), Model: "reviewer"},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	history := []ChatMessage{{Role: "user", Content: "Run explicit-pro"}}
	for ev := range StartStream(ctx, cfg, history, AgentMode_Auto, t.TempDir(), "", "", "flash", WorkingModeDefault) {
		switch m := ev.(type) {
		case ToolCallStartMsg:
			if m.ReviewCh != nil {
				m.ReviewCh <- m.Name == "Workflow"
			}
		case ToolCallResultMsg:
			if !m.Success {
				t.Errorf("%s failed: %s", m.Name, m.Output)
			}
		case StreamErrMsg:
			t.Error(m.Err)
		}
	}
	if err := ctx.Err(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"flash/parent", "pro/reviewer", "flash/parent"}; !slices.Equal(calls, want) {
		t.Fatalf("requests = %v, want %v", calls, want)
	}
}

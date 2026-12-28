package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"

	"axoncode/agent"
	"axoncode/app"
	"axoncode/config"
	"axoncode/runner"
)

// Check the actual request: max_tokens must be absent, not JSON 0 or null.
func TestMaxTokensRequests(t *testing.T) {
	roles := []string{"flash", "pro"}
	startup := func(t *testing.T) agent.ModelConfig {
		t.Helper()
		c, setup, err := loadOrEmptyConfig()
		if err != nil || setup {
			t.Fatalf("startup: setup=%v err=%v", setup, err)
		}
		return toAgentConfig(c)
	}
	send := func(t *testing.T, models agent.ModelConfig, endpoint string) {
		t.Helper()
		if models.Flash.BaseURL != endpoint || models.Pro.BaseURL != endpoint ||
			models.Flash.APIKey != "" || models.Pro.APIKey != "" {
			t.Fatal("expected only the local mock without credentials")
		}
		for _, role := range roles {
			history := []agent.ChatMessage{{Role: "user", Content: "test"}}
			for ev := range agent.StartStream(t.Context(), models, history, agent.AgentMode_Auto, "", "", "", role, agent.WorkingModeDefault) {
				if e, ok := ev.(agent.StreamErrMsg); ok {
					t.Error(e.Err)
				}
			}
		}
	}

	// A fresh process reads the saved model.yaml and sends both requests to the parent's server.
	const restartURL = "AXONCODE_TEST_MAX_TOKENS_URL"
	if endpoint := os.Getenv(restartURL); endpoint != "" {
		send(t, startup(t), endpoint)
		return
	}
	for _, tc := range []struct{ provider, want string }{
		{"kimi", ""}, {"qwen", ""}, {"mimo", "131072"}, {"deepseek", ""},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			type request struct {
				Model     string
				MaxTokens json.RawMessage `json:"max_tokens"`
				Effort    string          `json:"reasoning_effort"`
			}
			requests := make(chan request, len(roles))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "" {
					t.Error("unexpected chat endpoint, method or credentials")
				}
				var req request
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
				}
				select {
				case requests <- req:
				default:
					t.Error("unexpected extra request")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`, "\n\ndata: [DONE]\n\n")
			}))
			defer srv.Close()

			cfg := config.DefaultFor(tc.provider, "")
			if tc.provider == "deepseek" {
				// Override the positive preset for both roles.
				cfg.Flash.MaxTokens, cfg.Pro.MaxTokens = 0, 0
			}
			cfg.Flash.BaseURL, cfg.Pro.BaseURL = srv.URL, srv.URL
			check := func(stage, flashEffort string) {
				t.Helper()
				for _, role := range roles {
					model, effort := cfg.Flash.Model, flashEffort
					if role == "pro" {
						model, effort = cfg.Pro.Model, ""
					}
					select {
					case got := <-requests:
						if got.Model != model || string(got.MaxTokens) != tc.want || got.Effort != effort {
							t.Errorf("%s/%s: model=%q max_tokens=%q effort=%q, want %q %q %q", stage, role, got.Model, got.MaxTokens, got.Effort, model, tc.want, effort)
						}
					default:
						t.Fatalf("%s/%s: no request", stage, role)
					}
				}
			}
			send(t, toAgentConfig(cfg), srv.URL)
			check("initial", "")
			if err := config.Save(cfg); err != nil {
				t.Fatal(err)
			}
			loaded, err := config.Load()
			if err != nil {
				t.Fatal(err)
			}
			send(t, toAgentConfig(loaded), srv.URL)
			check("reload", "")

			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMaxTokensRequests$")
			cmd.Env = append(os.Environ(), restartURL+"="+srv.URL)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("fresh process: %v\n%s", err, out)
			}
			check("restart", "")

			s := app.New(runner.Request{Models: startup(t)}, false, false)
			defer s.Close()
			if _, err := s.SetReasoning("flash", "effort", "high"); err != nil {
				t.Fatal(err)
			}
			send(t, startup(t), srv.URL)
			check("reasoning", "high")
		})
	}
}

package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"axoncode/agent"
	"axoncode/tools"
)

func TestMain(m *testing.M) {
	tools.RunSandboxTrampolineIfRequested()
	os.Exit(m.Run())
}

func TestSandboxEntrypoints(t *testing.T) {
	bin := t.TempDir()
	exe := filepath.Join(bin, "docker")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", exe, "./testdata/sandbox").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("AXONCODE_LSP", "on")
	t.Setenv("AXONCODE_LSP_GOPLS", exe)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	oldLoaded, oldState := metaLoaded, metaState
	metaLoaded = false
	t.Cleanup(func() {
		metaLoaded, metaState = oldLoaded, oldState
		tools.SetSandboxMode(tools.SandboxNative)
		tools.SetSandboxDockerImage("")
	})
	url, _ := goalServer(t, "ok")
	models := agent.ModelConfig{Flash: agent.ModelEntry{BaseURL: url, Model: "mock"}}
	diagnostics := func() tools.ToolResult {
		return tools.CodeGraph(map[string]any{"op": "diagnostics", "path": "sample.go"})
	}
	for _, entry := range []string{"exec", "open"} {
		cases := []string{"missing", "docker", "off", "native", "running", "stopped", "mismatch", "foreign", "down"}
		if entry == "exec" {
			cases = append(cases, "cancel", "error", "docker-error")
		} else {
			cases = append(cases, "switch")
		}
		for _, mode := range cases {
			t.Run(entry+"/"+mode, func(t *testing.T) {
				dir := t.TempDir()
				t.Chdir(dir)
				dir, err := os.Getwd()
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile("sample.go", []byte("package sample\n"), 0600); err != nil {
					t.Fatal(err)
				}
				log := filepath.Join(dir, "calls")
				t.Setenv("SANDBOX_TEST_LOG", log)
				want := tools.SandboxMode(mode)
				image := "ubuntu:24.04"
				switch mode {
				case "missing":
					if err := os.Remove(metaPath()); err != nil && !os.IsNotExist(err) {
						t.Fatal(err)
					}
					want = tools.SandboxNative
				case "switch":
					want = tools.SandboxNative
				case "docker", "running", "stopped", "mismatch", "foreign", "down", "cancel", "docker-error":
					want = tools.SandboxDocker
					image = "custom:7"
				case "error":
					want = tools.SandboxOff
				}
				if mode == "down" {
					t.Setenv("SANDBOX_TEST_DOWN", "1")
				}
				t.Setenv("SANDBOX_TEST_CONTAINER", mode)
				if mode != "missing" {
					UpdateSettings(func(p *Preferences) {
						p.Sandbox = string(want)
						p.SandboxDockerImage = ""
						if want == tools.SandboxDocker {
							p.SandboxDockerImage = image
						}
					})
				}
				metaLoaded = false // read the persisted settings like a new process
				tools.SetSandboxMode(tools.SandboxOff)
				if want == tools.SandboxOff || want == tools.SandboxDocker {
					tools.SetSandboxMode(tools.SandboxNative)
				}
				tools.SetSandboxDockerImage("stale")
				checked := false
				check := func() {
					if checked {
						return
					}
					checked = true
					if tools.CurrentSandboxMode() != want || tools.SandboxDockerImage() != image {
						t.Errorf("got %s %s", tools.CurrentSandboxMode(), tools.SandboxDockerImage())
					}
					if want == tools.SandboxDocker {
						if r := diagnostics(); r.Success || !strings.Contains(r.Output, "Docker") {
							t.Errorf("diagnostics: %+v", r)
						}
						if _, err := tools.EnsureDockerContainer(); (err != nil) != (mode == "mismatch" || mode == "foreign") {
							t.Errorf("unexpected container result: %v", err)
						} else if mode == "mismatch" && (!strings.Contains(err.Error(), "wrong:1") || !strings.Contains(err.Error(), image) || !strings.Contains(err.Error(), "docker rename existing-id ")) {
							t.Error(err)
						}
					} else if want == tools.SandboxOff {
						diagnostics()
					}
				}
				if entry == "open" {
					var w *Workspace
					w, err = Open(models)
					if err == nil {
						check()
						if mode == "switch" {
							testSandboxSwitch(t, w, log, diagnostics)
						}
						w.Close()
					}
				} else {
					ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
					defer cancel()
					cfg := models
					prompt := "hello"
					if mode == "cancel" {
						srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
							// 读完请求体，让 HTTP 服务端能及时感知客户端断开。
							if _, err := io.Copy(io.Discard, r.Body); err != nil {
								t.Errorf("read request body: %v", err)
								return
							}
							w.Header().Set("Content-Type", "text/event-stream")
							fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"pending\"}}]}\n\n")
							w.(http.Flusher).Flush()
							// 等客户端真正取消请求。直接等父 ctx 会抢在取消传到 Runner 前
							// 结束响应，让客户端误把正常 EOF 当成生成完成。
							<-r.Context().Done()
						}))
						t.Cleanup(srv.Close)
						cfg.Flash.BaseURL = srv.URL
					}
					if mode == "error" {
						prompt = ""
					}
					if mode == "docker-error" {
						cfg.Flash.BaseURL = sandboxErrorServer(t)
					}
					err = Execute(ctx, cfg, prompt, func(string) {
						if mode == "docker-error" {
							return
						}
						check()
						if mode == "cancel" {
							cancel()
						}
					})
				}
				switch mode {
				case "down":
					if err == nil || !strings.Contains(err.Error(), "meta.json") || checked || tools.CurrentSandboxMode() != tools.SandboxDocker {
						t.Fatalf("docker unavailable: %v", err)
					}
				case "cancel":
					if !checked || !errors.Is(err, context.Canceled) {
						t.Fatalf("expected cancellation after first token: checked=%v err=%v", checked, err)
					}
				case "error":
					if err == nil {
						t.Fatal("expected empty input error")
					}
				case "docker-error":
					if err == nil || !strings.Contains(err.Error(), "mock failure") {
						t.Fatalf("expected model error, got %v", err)
					}
				default:
					if err != nil || !checked {
						t.Fatalf("checked=%v err=%v", checked, err)
					}
				}
				// Removing the Docker guard must not revive a closed workspace.
				tools.SetSandboxMode(tools.SandboxOff)
				diagnostics()
				data, err := os.ReadFile(log)
				if err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				calls := string(data)
				wantStarts := 0
				if mode == "off" || mode == "switch" {
					wantStarts = 1
				}
				if strings.Count(calls, "gopls\n") != wantStarts {
					t.Fatalf("unexpected host starts: %q", calls)
				}
				if mode == "switch" {
					if strings.Count(calls, "run -d") != 2 {
						t.Fatal(calls)
					}
					for _, img := range []string{"custom:1", "custom:2"} {
						mount := "-v " + dir + ":/workspace -w /workspace " + img + " "
						if !strings.Contains(calls, mount) || !strings.Contains(calls, "rm -f test-container-id-"+img+"\n") {
							t.Fatalf("unexpected mount or cleanup for %s: %s", img, calls)
						}
					}
				} else if mode == "docker" || mode == "cancel" || mode == "docker-error" {
					if !strings.Contains(calls, "-v "+dir+":/workspace -w /workspace custom:7 ") || !strings.Contains(calls, "rm -f test-container-id") {
						t.Fatal(calls)
					}
				} else if strings.Contains(calls, "rm -f") {
					t.Fatalf("removed unrelated container: %s", calls)
				}
				if strings.Contains(calls, "stop existing-id") != (mode == "stopped") {
					t.Fatalf("unexpected container stop: %s", calls)
				}
			})
		}
	}
}

func testSandboxSwitch(t *testing.T, w *Workspace, log string, diagnostics func() tools.ToolResult) {
	t.Helper()
	if r := diagnostics(); !r.Success {
		t.Error(r)
	}
	for _, image := range []string{"custom:1", "custom:2", "custom:1"} {
		if err := w.SetDockerImage(image); err != nil {
			t.Error(err)
			return
		}
		if err := w.SetControl("sandbox", "docker"); err != nil {
			t.Error(err)
			return
		}
		if data, err := os.ReadFile(log); err != nil || !strings.Contains(string(data), "shutdown") {
			t.Errorf("native server not shut down: %s %v", data, err)
		}
		if r := diagnostics(); r.Success || !strings.Contains(r.Output, "Docker") {
			t.Error(r)
		}
		if id, err := tools.EnsureDockerContainer(); err != nil || id != "test-container-id-"+image {
			t.Errorf("image %s got %q %v", image, id, err)
		}
	}
}

// Run both tools through the model loop before failing the final request.
func sandboxErrorServer(t *testing.T) string {
	var step atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var name, args string
		switch step.Add(1) {
		case 1:
			name, args = "CodeGraph", `{"op":"diagnostics","path":"sample.go"}`
		case 2:
			if !strings.Contains(string(body), "LSP 未启用") {
				t.Error("missing Docker diagnostics result")
			}
			name, args = "Bash", `{"command":"echo hello"}`
		default:
			if !strings.Contains(string(body), "sandbox-command-output") {
				t.Error("missing sandbox command output")
			}
			http.Error(w, `{"error":{"message":"mock failure"}}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_%s","type":"function","function":{"name":%q,"arguments":%q}}]}}]}`+"\n\n", name, name, args)
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

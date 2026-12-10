package config

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestModelListEndpointCandidates(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"https://api.openai.com/v1", []string{"https://api.openai.com/v1/models"}},
		{"https://api.openai.com/v1/", []string{"https://api.openai.com/v1/models"}},
		{"https://api.openai.com/v1/chat/completions", []string{"https://api.openai.com/v1/models"}},
		{"https://api.openai.com/v1/models", []string{"https://api.openai.com/v1/models"}},
		{"https://api.deepseek.com", []string{"https://api.deepseek.com/v1/models", "https://api.deepseek.com/models"}},
		{"https://dashscope.aliyuncs.com/compatible-mode/v1", []string{"https://dashscope.aliyuncs.com/compatible-mode/v1/models"}},
	}
	for _, tc := range cases {
		got, err := ModelListEndpointCandidates(tc.in)
		if err != nil {
			t.Fatalf("ModelListEndpointCandidates(%q) err = %v", tc.in, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ModelListEndpointCandidates(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{"", "not-a-url", "ftp://example.com"} {
		if _, err := ModelListEndpointCandidates(bad); err == nil {
			t.Errorf("ModelListEndpointCandidates(%q) expected error", bad)
		}
	}
}

func TestFetchModelsOpenAIAndFallback(t *testing.T) {
	// 1. 标准 OpenAI /v1/models + Bearer 鉴权 + 去重排序
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o"},{"id":"claude-3.5-sonnet"},{"id":"gpt-4o"}]}`))
	}))
	defer srv.Close()

	models, err := FetchModels(context.Background(), srv.URL+"/v1", "sk-secret")
	if err != nil {
		t.Fatalf("FetchModels err = %v", err)
	}
	if gotAuth != "Bearer sk-secret" {
		t.Fatalf("Authorization = %q, want Bearer sk-secret", gotAuth)
	}
	want := []string{"claude-3.5-sonnet", "gpt-4o"}
	if !reflect.DeepEqual(models, want) {
		t.Fatalf("models = %v, want %v", models, want)
	}

	// 2. 仅填根域名，/v1/models 返回 404 时自动回退到 /models，并支持 {"models":[{"name":"models/..."}]}
	srvFallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/models" {
			_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-pro"},{"id":"deepseek-chat"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srvFallback.Close()

	models2, err := FetchModels(context.Background(), srvFallback.URL, "")
	if err != nil {
		t.Fatalf("FetchModels fallback err = %v", err)
	}
	want2 := []string{"deepseek-chat", "gemini-2.5-pro"}
	if !reflect.DeepEqual(models2, want2) {
		t.Fatalf("fallback models = %v, want %v", models2, want2)
	}

	// 3. 401 返回 ErrModelsAuthRequired
	srvAuth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srvAuth.Close()

	if _, err := FetchModels(context.Background(), srvAuth.URL+"/v1", ""); !errors.Is(err, ErrModelsAuthRequired) {
		t.Fatalf("expected ErrModelsAuthRequired, got %v", err)
	}
}

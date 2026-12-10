package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	fetchModelsTimeout  = 10 * time.Second
	fetchModelsMaxBytes = 4 << 20 // 4 MiB 上限，防止异常端点返回超大响应撑爆内存
)

// ErrModelsAuthRequired 表示目标端点要求认证（HTTP 401/403），常用于提示用户填写或检查 API key。
var ErrModelsAuthRequired = errors.New("authentication required")

// ModelListEndpointCandidates 根据用户填写的 base_url 生成 OpenAI 兼容 /models 探测候选地址（按优先级排序）。
// 支持多种常见写法：
//   - https://api.openai.com/v1                     -> .../v1/models
//   - https://api.deepseek.com                      -> .../v1/models, .../models
//   - https://api.openai.com/v1/chat/completions    -> .../v1/models
//   - http://localhost:11434/v1                     -> .../v1/models
func ModelListEndpointCandidates(baseURL string) ([]string, error) {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return nil, errors.New("base_url is empty")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid base_url %q", raw)
	}

	// 去掉末尾斜杠与误填的补全端点后缀
	p := strings.TrimRight(u.Path, "/")
	for _, suffix := range []string{"/chat/completions", "/completions", "/responses"} {
		if strings.HasSuffix(strings.ToLower(p), suffix) {
			p = strings.TrimRight(p[:len(p)-len(suffix)], "/")
			break
		}
	}

	build := func(path string) string {
		clone := *u
		clone.Path = path
		clone.RawQuery = ""
		clone.Fragment = ""
		return clone.String()
	}

	if strings.HasSuffix(strings.ToLower(p), "/models") {
		return []string{build(p)}, nil
	}

	// 若路径已包含版本/前缀段（如 /v1、/v1beta、/api/v1、/compatible-mode/v1），直接追加 /models；
	// 若仅填了根域名（如 https://api.deepseek.com 或 http://localhost:11434），优先试 /v1/models 再退 /models。
	if p != "" {
		return []string{build(p + "/models")}, nil
	}
	return []string{build("/v1/models"), build("/models")}, nil
}

// FetchModels 从 OpenAI 兼容端点自动拉取可用模型 ID 列表（去重并按字母序排序）。
// apiKey 为空时不发送 Authorization 头，兼容 Ollama / vLLM / LM Studio 等免鉴权本地端点。
func FetchModels(ctx context.Context, baseURL, apiKey string) ([]string, error) {
	candidates, err := ModelListEndpointCandidates(baseURL)
	if err != nil {
		return nil, err
	}

	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, fetchModelsTimeout)
		defer cancel()
	}

	client := &http.Client{Timeout: fetchModelsTimeout}
	var lastErr error

	for idx, endpoint := range candidates {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		if key := strings.TrimSpace(apiKey); key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}

		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, fetchModelsMaxBytes))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}

		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, fmt.Errorf("%w (HTTP %d)", ErrModelsAuthRequired, resp.StatusCode)
		}
		if (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed) && idx+1 < len(candidates) {
			lastErr = fmt.Errorf("HTTP %d from %s", resp.StatusCode, endpoint)
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			snippet := strings.TrimSpace(string(body))
			if len(snippet) > 120 {
				snippet = snippet[:120] + "…"
			}
			if snippet != "" {
				return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, snippet)
			}
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}

		models, parseErr := parseModelListJSON(body)
		if parseErr != nil {
			return nil, parseErr
		}
		if len(models) == 0 {
			return nil, errors.New("endpoint returned an empty model list")
		}
		return models, nil
	}

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("failed to fetch models")
}

// parseModelListJSON 解析 OpenAI 标准 `{"data":[{"id":"..."}]}` 及常见兼容响应格式。
func parseModelListJSON(body []byte) ([]string, error) {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return nil, errors.New("empty response body")
	}

	type modelItem struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}

	seen := make(map[string]struct{})
	var out []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	addItem := func(it modelItem) {
		if id := strings.TrimSpace(it.ID); id != "" {
			add(id)
			return
		}
		if name := strings.TrimSpace(it.Name); name != "" {
			add(strings.TrimPrefix(name, "models/"))
		}
	}

	// 1. 对象包裹：{"data":[...]} 或 {"models":[...]}
	if strings.HasPrefix(trimmed, "{") {
		var env struct {
			Data   []modelItem `json:"data"`
			Models []modelItem `json:"models"`
		}
		if err := json.Unmarshal(body, &env); err != nil {
			return nil, fmt.Errorf("parse models JSON: %w", err)
		}
		for _, it := range env.Data {
			addItem(it)
		}
		for _, it := range env.Models {
			addItem(it)
		}
	} else if strings.HasPrefix(trimmed, "[") {
		// 2. 裸数组兜底：["m1","m2"] 或 [{"id":"m1"}]
		var strArr []string
		if err := json.Unmarshal(body, &strArr); err == nil {
			for _, s := range strArr {
				add(s)
			}
		} else {
			var objArr []modelItem
			if err := json.Unmarshal(body, &objArr); err != nil {
				return nil, fmt.Errorf("parse models array: %w", err)
			}
			for _, it := range objArr {
				addItem(it)
			}
		}
	} else {
		return nil, errors.New("unexpected non-JSON response")
	}

	sort.Slice(out, func(i, j int) bool {
		li, lj := strings.ToLower(out[i]), strings.ToLower(out[j])
		if li != lj {
			return li < lj
		}
		return out[i] < out[j]
	})
	return out, nil
}

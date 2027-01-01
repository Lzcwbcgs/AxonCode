package tui

import "axoncode/agent"

// compactCtxWin 返回压缩基准窗口 —— 所有"上下文占了多少"的判断都必须用它,包括:
// 压缩触发线、影子压缩档位、以及右栏那个百分比的分母。
func (m *model) compactCtxWin() int {
	_, entry := m.models.Selected(m.modelPin)
	if w := entry.ContextWindow; w > 0 {
		return w
	}
	return 65536
}

// lastPromptTokens 返回"下一次请求 prompt 大约多大"的 token 数,用于压缩触发判断。
// 优先用 API 上次返回的真实 prompt_tokens(精确);若没有(后端没返回 usage)则退回本地估算。
func (m *model) lastPromptTokens() int {
	if m.lastUsage != nil && m.lastUsage.PromptTokens > 0 {
		return m.lastUsage.PromptTokens
	}
	return m.estimatePromptTokens()
}

// estimateHistoryTokens / estimatePromptTokens 是 agent 包压缩估算的薄封装,填入本 model 的字段。
// token 估算与 tiktoken 分词器都已下沉到 agent/compact.go。
func (m *model) estimateHistoryTokens() int {
	return agent.EstimateHistoryTokens(m.history)
}

func (m *model) estimatePromptTokens() int {
	return agent.EstimatePromptTokens(m.workspace, m.skillCatalog, m.summary, m.history)
}

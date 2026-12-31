package tui

import (
	"testing"
	"testing/synctest"
	"time"

	"axoncode/agent"
	"axoncode/runner"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
)

// 带 key 的 model:balanceProbeCmd 只在有 key + base_url 时才返回非 nil,
// 否则测不出「探了」和「没探」的区别。
func balanceTestModel() model {
	m := model{}
	m.input = textarea.New()
	m.chatContent = newChatLog(1 << 20)
	m.chatViewport = viewport.New()
	m.models = agent.ModelConfig{
		Flash: agent.ModelEntry{BaseURL: "https://example.invalid/v1", APIKey: "k", Model: "m"},
	}
	return m
}

// 前置:确认这个 model 下探测命令确实是非 nil 的,否则下面的断言全是假阳性。
func TestBalanceProbeCmdNonNilWithKey(t *testing.T) {
	m := balanceTestModel()
	if balanceProbeCmd(m.models) == nil {
		t.Fatal("前置失败:有 key 时 balanceProbeCmd 不该返回 nil,后续用例将无法区分探/不探")
	}
	m.models.Flash.APIKey = ""
	if balanceProbeCmd(m.models) != nil {
		t.Fatal("前置失败:无 key 时 balanceProbeCmd 应返回 nil")
	}
}

// 代数相符 → 延迟重探真的会去查。
func TestBalanceSettleTickFiresWhenGenMatches(t *testing.T) {
	m := balanceTestModel()
	m.balanceGen = 3

	_, cmd := m.Update(balanceSettleTickMsg{gen: 3})
	if cmd == nil {
		t.Error("❌ 代数相符时应发出余额探测命令,实际 nil(延迟重探没生效)")
	}
}

// 防抖核心:代数过期 → 丢弃,不去查。
// 否则连聊 N 轮就会攒 N 个待触发的钟,到点一起打接口。
func TestBalanceSettleTickDroppedWhenStale(t *testing.T) {
	m := balanceTestModel()
	m.balanceGen = 5 // 期间又答了几轮,已有更晚的钟在排队

	_, cmd := m.Update(balanceSettleTickMsg{gen: 2}) // 旧钟到点
	if cmd != nil {
		t.Error("❌ 过期的钟仍触发了探测 → 连续对话会攒一堆钟、白打接口(防抖失效)")
	}
}

func TestBalanceStreamDoneWithoutKey(t *testing.T) {
	m := balanceTestModel()
	m.models.Flash.APIKey = ""
	m.turn = &runner.Turn{}
	if _, cmd := m.Update(agent.StreamDoneMsg{}); cmd != nil {
		t.Fatal("无密钥时不应安排余额查询或延迟校准")
	}
}

// 运行实际回合结束命令。测试供应商不支持余额查询，会立即返回 balanceMsg，不访问网络。
func TestBalanceSettleDebounceAcrossTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := balanceTestModel()
		finish := func() <-chan tea.Msg {
			t.Helper()
			m.turn = &runner.Turn{}
			m.streaming = true
			next, cmd := m.Update(agent.StreamDoneMsg{})
			m = next.(model)
			if cmd == nil {
				t.Fatal("回合结束未发出余额查询")
			}
			batch, ok := cmd().(tea.BatchMsg)
			if !ok || len(batch) != 2 {
				t.Fatal("应同时安排即时查询和延迟校准")
			}
			results := make(chan tea.Msg, len(batch))
			start := time.Now()
			for _, run := range batch {
				go func() { results <- run() }()
			}
			if _, ok := (<-results).(balanceMsg); !ok || time.Since(start) != 0 {
				t.Fatal("回合结束应立即查询余额")
			}
			return results
		}

		first := finish()
		time.Sleep(time.Minute)
		last := finish()
		if _, cmd := m.Update(agent.StreamDoneMsg{}); cmd != nil {
			t.Fatal("重复结束事件不应再次刷新")
		}
		start := time.Now()
		if _, cmd := m.Update(<-first); cmd != nil {
			t.Fatal("上一轮延迟查询应已失效")
		}
		_, cmd := m.Update(<-last)
		if time.Since(start) != 5*time.Minute || cmd == nil {
			t.Fatal("最后一轮结束 5 分钟后应触发校准")
		}
		if _, ok := cmd().(balanceMsg); !ok {
			t.Fatal("校准命令未返回余额回执")
		}
	})
}

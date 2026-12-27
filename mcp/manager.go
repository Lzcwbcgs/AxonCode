package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"axoncode/tools"
)

// ServerConfig 是一个 MCP server 的配置。URL 非空 = http(Streamable HTTP)传输;
// 否则 = stdio(用 Command/Args/Env 拉子进程)。Headers 给 http 传输带认证头等。
type ServerConfig struct {
	Name    string            `json:"name"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// configFile 是 MCP server 配置的落盘位置:~/.axoncode/mcp.json。
func configFile() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".axoncode", "mcp.json"), nil
}

type configDoc struct {
	Servers []ServerConfig `json:"servers"`
}

// LoadConfig 读取 ~/.axoncode/mcp.json;文件不存在返回空列表(非错误)。
func LoadConfig() ([]ServerConfig, error) {
	path, err := configFile()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc configDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("mcp.json 解析失败: %w", err)
	}
	return doc.Servers, nil
}

// SaveConfig 原子写回 ~/.axoncode/mcp.json。
func SaveConfig(servers []ServerConfig) error {
	path, err := configFile()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(configDoc{Servers: servers}, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// AddServer 把一个 server 加进配置(同名覆盖)并保存。
func AddServer(s ServerConfig) error {
	servers, err := LoadConfig()
	if err != nil {
		return err
	}
	replaced := false
	for i := range servers {
		if servers[i].Name == s.Name {
			servers[i] = s
			replaced = true
			break
		}
	}
	if !replaced {
		servers = append(servers, s)
	}
	return SaveConfig(servers)
}

// DeleteServer 按名删除并保存;返回是否删到。
func DeleteServer(name string) (bool, error) {
	servers, err := LoadConfig()
	if err != nil {
		return false, err
	}
	out := servers[:0]
	found := false
	for _, s := range servers {
		if s.Name == name {
			found = true
			continue
		}
		out = append(out, s)
	}
	if !found {
		return false, nil
	}
	return true, SaveConfig(out)
}

// ServerStatus 是某个 server 的连接状态(给 /mcp-list 展示)。
type ServerStatus struct {
	Name      string
	Connected bool
	ToolCount int
	Err       string
}

// restartCooldown 是同一个 MCP server 两次自动重启之间的最短间隔。
// 5s 防止真坏的 server 被反复杀重启把 CPU 打满 / 把孤儿进程刷屏;
// 短于 5s 的"重启请求"会直接拒掉,本次调用拿到错误,模型自然换工具或推迟重试。
//
// var 而非 const:测试可调小到 100ms 量级。
var restartCooldown = 5 * time.Second

// 每次连接独占一个实例。仅当前实例能发布状态、工具或发起自动重连。
type serverConn struct {
	cfg         ServerConfig
	client      *Client // 握手前即登记，Disconnect 和 Close 可中止阻塞的请求
	ready       bool
	err         error
	defs        []ToolDef
	lastRestart time.Time
}

type Manager struct {
	mu        sync.Mutex
	servers   map[string]*serverConn
	closed    bool
	workers   sync.WaitGroup
	closeOnce sync.Once
	unpublish func()
}

var errClosed = errors.New("MCP 管理器已关闭")
var errReplaced = errors.New("MCP 连接已移除或替换")

func NewManager() *Manager {
	return &Manager{servers: make(map[string]*serverConn)}
}

// 先在锁内登记，再启动后台任务。即使 goroutine 尚未调度，删除也能使它失效。
func (m *Manager) beginLocked(cfg ServerConfig) (*serverConn, func() error) {
	var old *Client
	if prev := m.servers[cfg.Name]; prev != nil {
		old = prev.client
	}
	s := &serverConn{cfg: cfg}
	m.servers[cfg.Name] = s
	m.workers.Add(1)
	if old != nil {
		m.publishLocked()
	}
	return s, func() error {
		defer m.workers.Done()
		if old != nil {
			old.Close()
		}
		return m.connect(s)
	}
}

func (m *Manager) ConnectAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	servers, _ := LoadConfig()
	for _, cfg := range servers {
		_, run := m.beginLocked(cfg)
		go run()
	}
}

func (m *Manager) ConnectAsync(cfg ServerConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errClosed
	}
	_, run := m.beginLocked(cfg)
	go run()
	return nil
}

func (m *Manager) Connect(cfg ServerConfig) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errClosed
	}
	_, run := m.beginLocked(cfg)
	m.mu.Unlock()
	return run()
}

func (m *Manager) connect(s *serverConn) error {
	name := s.cfg.Name
	m.mu.Lock()
	current := m.servers[name] == s
	m.mu.Unlock()
	if !current {
		return errReplaced
	}

	c, err := newClient(s.cfg)
	var defs []ToolDef
	if err == nil {
		m.mu.Lock()
		if m.servers[name] != s {
			m.mu.Unlock()
			c.Close()
			return errReplaced
		}
		s.client = c
		m.mu.Unlock()
		if err = c.initialize(); err == nil {
			defs, err = c.ListTools()
			if err != nil {
				err = fmt.Errorf("tools/list 失败: %w", err)
			}
		}
		if err != nil {
			c.Close()
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.servers[name] != s {
		return errReplaced
	}
	s.err = err
	if err != nil {
		s.client = nil
		return err
	}
	s.defs = defs
	s.ready = true
	m.publishLocked()
	return nil
}

func (m *Manager) Disconnect(name string) {
	m.mu.Lock()
	s := m.servers[name]
	if s != nil {
		delete(m.servers, name)
		m.publishLocked()
	}
	m.mu.Unlock()
	if s != nil && s.client != nil {
		s.client.Close()
	}
}

// Close 先撤销发布和连接资格，再在锁外中断握手、调用和进程，等待后台连接退出。
func (m *Manager) Close() {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		servers := m.servers
		m.servers = nil
		m.publishLocked()
		m.mu.Unlock()
		for _, s := range servers {
			if s.client != nil {
				s.client.Close()
			}
		}
		m.workers.Wait()
	})
}

func (m *Manager) Restart(name string) error {
	_, err := m.restart(name, nil)
	return err
}

func (m *Manager) restart(name string, expected *serverConn) (*serverConn, error) {
	m.mu.Lock()
	prev := m.servers[name]
	switch {
	case m.closed:
		m.mu.Unlock()
		return nil, errClosed
	case expected != nil && prev != expected:
		m.mu.Unlock()
		return nil, errReplaced
	case prev == nil:
		m.mu.Unlock()
		return nil, fmt.Errorf("无 %q 的 MCP 配置,无法重启", name)
	case time.Since(prev.lastRestart) < restartCooldown:
		m.mu.Unlock()
		return nil, fmt.Errorf("MCP %q 重启冷却中", name)
	case !prev.ready && prev.err == nil:
		m.mu.Unlock()
		return nil, fmt.Errorf("MCP %q 正在连接", name)
	}
	next, run := m.beginLocked(prev.cfg)
	next.lastRestart = time.Now()
	m.mu.Unlock()
	return next, run()
}

func (s *serverConn) retryable(name string) bool {
	for _, d := range s.defs {
		if d.Name == name {
			return d.Annotations.ReadOnly || d.Annotations.Idempotent
		}
	}
	return false
}

// 只在确定尚未发送，或重连前后都明确声明可重复执行时，允许再发一次。
// RPC / 工具业务错误原样返回，绝不根据错误文案猜测连接状态。
func (m *Manager) callToolWithRestart(name, tool string, args map[string]any) (string, error) {
	m.mu.Lock()
	s := m.servers[name]
	if m.closed {
		m.mu.Unlock()
		return "", errClosed
	}
	if s == nil || !s.ready && s.err == nil {
		m.mu.Unlock()
		return "", fmt.Errorf("MCP server %q 未连接", name)
	}
	m.mu.Unlock()
	var callErr error
	if s.ready {
		text, err := s.client.CallTool(tool, args)
		if !errors.Is(err, errNotSent) && !errors.Is(err, errUnknown) {
			return text, err
		}
		if errors.Is(err, errUnknown) && !s.retryable(tool) {
			return text, err
		}
		callErr = err
	}
	next, err := m.restart(name, s)
	if err != nil {
		return "", errors.Join(callErr, err)
	}
	if errors.Is(callErr, errUnknown) && !next.retryable(tool) {
		return "", callErr
	}
	text, retryErr := next.client.CallTool(tool, args)
	if retryErr != nil && errors.Is(callErr, errUnknown) {
		return text, errors.Join(callErr, retryErr)
	}
	return text, retryErr
}

func (m *Manager) getClient(name string) (*Client, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.servers[name]; s != nil && s.ready {
		return s.client, nil
	}
	return nil, fmt.Errorf("MCP server %q 未连接", name)
}

func (m *Manager) Status() []ServerStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ServerStatus, 0, len(m.servers))
	for name, s := range m.servers {
		st := ServerStatus{Name: name, Connected: s.ready, ToolCount: len(s.defs)}
		if s.err != nil {
			st.Err = s.err.Error()
		}
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (m *Manager) refreshTools() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.closed {
		m.publishLocked()
	}
}

// 使用握手阶段已取得的工具清单，状态和工具表在同一临界区更新，不在锁内请求网络。
func (m *Manager) publishLocked() {
	var out []tools.Tool
	for server, s := range m.servers {
		for _, d := range s.defs {
			toolName := d.Name
			params := schemaToToolParam(d.InputSchema)
			out = append(out, tools.Tool{
				Name:        "mcp__" + server + "__" + toolName,
				Description: fmt.Sprintf("[MCP:%s] %s", server, d.Description),
				Parameters:  params,
				Operation:   tools.Mutation, // MCP 工具行为未知,保守当作可写(review 模式会拦)
				Executor: func(args map[string]any) tools.ToolResult {
					text, err := m.callToolWithRestart(server, toolName, args)
					if err != nil {
						if text != "" {
							return tools.ToolResult{Output: text + "\n(" + err.Error() + ")", Success: false}
						}
						return tools.ToolResult{Output: "MCP 调用失败: " + err.Error(), Success: false}
					}
					return tools.ToolResult{Output: text, Success: true}
				},
			})
		}
	}
	if len(out) > 0 {
		m.unpublish = tools.SetMCPTools(out)
	} else if m.unpublish != nil {
		m.unpublish()
		m.unpublish = nil
	}
}

// schemaToToolParam 把 MCP 的 JSON Schema(inputSchema)转成 axoncode 的 ToolParam。
// 只取顶层 type/properties/required;复杂嵌套原样塞进 PropDef(LLM 能读 JSON Schema)。
func schemaToToolParam(schema map[string]any) tools.ToolParam {
	p := tools.ToolParam{Type: "object", Properties: map[string]tools.PropDef{}}
	if schema == nil {
		return p
	}
	if props, ok := schema["properties"].(map[string]any); ok {
		for name, raw := range props {
			pd := tools.PropDef{Type: "string"}
			if m, ok := raw.(map[string]any); ok {
				if t, ok := m["type"].(string); ok {
					pd.Type = t
				}
				if desc, ok := m["description"].(string); ok {
					pd.Description = desc
				}
				if items, ok := m["items"].(map[string]any); ok {
					pd.Items = items
				}
			}
			p.Properties[name] = pd
		}
	}
	if req, ok := schema["required"].([]any); ok {
		for _, r := range req {
			if s, ok := r.(string); ok {
				p.Required = append(p.Required, s)
			}
		}
	}
	return p
}

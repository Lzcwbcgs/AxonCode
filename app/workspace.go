package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"axoncode/agent"
	"axoncode/mcp"
	"axoncode/runner"
	"axoncode/session"
	"axoncode/skill"
	"axoncode/tools"
	"axoncode/workflow"
)

type Workspace struct {
	Relisten     func(string, int) (string, error)
	StartupNotes []string
	*Service
	Root      string
	Models    agent.ModelConfig
	Session   *session.Manager
	MCP       *mcp.Manager
	Skills    *Skills
	Catalog   string
	Workflows *workflow.Loader
	Orphaned  []session.OrphanRemoval
}

// 在 prepareTools 绑定 CodeGraph 之前恢复沙箱，避免宿主机 LSP 使用上次会话的权限。
func initSandbox() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	prefs := Settings()
	mode := tools.SandboxMode(prefs.Sandbox)
	if mode != tools.SandboxDocker && mode != tools.SandboxOff {
		mode = tools.SandboxNative
	}
	tools.SetSandboxMode(mode)
	if mode == tools.SandboxDocker {
		if err := tools.DockerAvailable(); err != nil {
			return "", fmt.Errorf("Docker 沙箱不可用: %w。请启动 Docker 后重试；如需改用本机执行，请将 ~/.axoncode/meta.json 中的 sandbox 设为 \"native\"", err)
		}
	}
	tools.SetSandboxWorkspace(wd)
	tools.SetSandboxDockerImage(prefs.SandboxDockerImage)
	return wd, nil
}

func closeTools() {
	tools.CloseLSP()
	tools.StopSandboxContainer()
	tools.SetMemorySession(nil)
	tools.SetSkillLoader(nil)
}

func Open(models agent.ModelConfig) (*Workspace, error) {
	wd, err := initSandbox()
	if err != nil {
		return nil, err
	}
	// 当前 workspace 的会话持久化。建/打开 ~/.axoncode/sessions/{sha1(wd)[:16]}/。
	sess, err := session.New(wd)
	if err != nil {
		closeTools()
		return nil, err
	}
	tools.SetMemorySession(sess)
	orphaned := session.CleanupOrphaned(sess.SessionID())
	// Skill 加载器:多来源发现(兼容 Claude Code / opencode / cursor / agents 生态)。
	// workspace 优先于 global,同名覆盖。任一目录不存在不报错。
	// 用户没建任何 skill 时 catalog 为空,system prompt 不挂"Available Skills"段。
	home, _ := os.UserHomeDir()
	skill.CleanupExtractedBuiltins(home) // 一次性清掉旧版解压到 ~/.axoncode/skills 的内置副本(现改为从 embed 加载)
	loader, skillCatalog := prepareTools(wd, home, models)
	// workflow:.axoncode/workflows/*.js(项目级覆盖全局),/workflow 命令加载执行。
	wfProjectDirs, wfGlobalDirs := workflow.DefaultDirs(wd, home)
	workflowLoader := workflow.New(wfProjectDirs, wfGlobalDirs)

	// MCP:后台连接 ~/.axoncode/mcp.json 里配置的 server,连上后把它们的工具注入给 LLM。
	// 失败只记状态、不影响启动;没配置则什么都不做。
	mcpMgr := mcp.NewManager()
	mcpMgr.ConnectAll()

	go tools.SweepPasteCache(7 * 24 * time.Hour)
	h, _ := runner.LoadHistory(sess)
	pending := len(h) > 0 || sess.LoadSummary() != ""
	if pending && sess.ConvTitle() == "" {
		for _, msg := range h {
			if msg.Role == "user" && strings.TrimSpace(msg.Content) != "" {
				r := []rune(strings.TrimSpace(msg.Content))
				sess.SetConvTitle(string(r[:min(40, len(r))]))
				break
			}
		}
	}
	pin := ModelPinDefault()
	if pin == "flash" && models.Flash.Model == "" || pin == "pro" && models.Pro.Model == "" {
		pin = "auto"
	}
	for _, entry := range []*agent.ModelEntry{&models.Flash, &models.Pro} {
		if c, ok := Settings().ModelCaps[entry.Model+"@"+entry.BaseURL]; ok {
			entry.Vision = c.Vision
		}
	}
	svc := New(runner.Request{Models: models, Workspace: wd, SkillCatalog: skillCatalog, Session: sess, ForceRole: pin}, true, pending)
	return &Workspace{Service: svc, Root: wd, Session: sess, Models: models, Skills: &Skills{loader: loader, owner: svc}, Catalog: skillCatalog, Workflows: workflowLoader, MCP: mcpMgr, Orphaned: orphaned}, nil
}

func (w *Workspace) Close() {
	if w.MCP != nil {
		w.MCP.Close()
	}
	w.Service.Close()
	closeTools()
}

func (w *Workspace) AddMCP(cfg mcp.ServerConfig) error {
	if err := mcp.AddServer(cfg); err != nil {
		return err
	}
	return w.MCP.ConnectAsync(cfg)
}

func (w *Workspace) DeleteMCP(name string) error {
	if _, err := mcp.DeleteServer(name); err != nil {
		return err
	}
	w.MCP.Disconnect(name)
	return nil
}

func prepareTools(wd, home string, models agent.ModelConfig) (*skill.Loader, string) {
	workspaceSkillDirs := []string{
		filepath.Join(wd, ".axoncode", "skills"),
	}
	globalSkillDirs := []string{
		filepath.Join(home, ".agents", "skills"),
		filepath.Join(home, ".claude", "skills"),
		filepath.Join(home, ".axoncode", "skills"),
	}
	loader := skill.New(workspaceSkillDirs, globalSkillDirs)
	tools.SetSkillLoader(loader)
	skillCatalog := skill.Catalog(loader)

	// 代码图谱:绑定到当前 workspace 根,懒构建(首次 CodeGraph 调用时才遍历解析)。
	tools.SetCodeGraphRoot(wd)

	// 单次 Write 的 content 上限:按上下文窗口自适应算出来注入工具层(见 agent.WriteContentLimitFor)。
	// 大写入的参数进了 assistant.tool_calls 就压不掉也回收不了(compact 保护最近 2 轮、reclaim 只管
	// role=tool 的输出),小窗口模型单条就能顶爆,所以只能在源头挡。换模型(窗口变了)时要重设。
	tools.SetWriteContentLimit(agent.WriteContentLimitFor(models))

	agent.RefreshPreferences(wd)
	return loader, skillCatalog
}

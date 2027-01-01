package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"axoncode/agent"
	"axoncode/app"
	"axoncode/cli"
	"axoncode/codegraph"
	"axoncode/config"
	"axoncode/internal/lsp"
	"axoncode/tools"
)

// 由 goreleaser 在 build 时通过 -ldflags "-X main.version=..." 注入。
// dev 构建(直接 go build .)保留默认值,便于在本地区分。
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	// 必须先处理 Linux Landlock 或 Windows 私有控制台的子进程入口。
	tools.RunSandboxTrampolineIfRequested()

	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "-v" || os.Args[1] == "version") {
		fmt.Printf("AxonCode %s (commit %s, built %s)\n", version, commit, date)
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "/lsp" || os.Args[1] == "lsp") {
		if err := cli.RunLSP(context.Background(), os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "lsp" {
		os.Exit(runLSP(os.Args[2:], os.Stdout, os.Stderr))
	}
	// 隐藏子命令:代码图谱构建子进程(由 codegraph.buildViaSubprocess re-exec 自身触发)。
	// 在受内存看门狗限额的本进程里建图、gob 写 stdout,超内存自杀——防 tree-sitter / go-types
	// 失控分配拖垮主进程(issue #115)。必须在加载配置 / 起 TUI 之前拦掉。
	if len(os.Args) > 2 && os.Args[1] == "__codegraph-build" {
		mode := "quick"
		if len(os.Args) > 3 {
			mode = os.Args[3]
		}
		if err := codegraph.BuildAndEncode(os.Args[2], mode, os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "upgrade" || os.Args[1] == "update" || os.Args[1] == "uninstall") {
		if err := manageInstallation(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	// axoncode exec [--mode plan|auto] "<任务>" —— 非交互一次性执行,结果打到 stdout,可脚本化 / 管道。
	// 也可从 stdin 接管道输入(cat x | axoncode exec "分析这段")。默认 auto(全工具,不弹审批)。
	if len(os.Args) > 1 && os.Args[1] == "exec" {
		runExecAndExit(os.Args[2:])
	}
	cfg, needsSetup, err := loadOrEmptyConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
	if err := runInteractive(toAgentConfig(cfg), needsSetup); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func runLSP(args []string, out, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "doctor" {
		lsp.Doctor(out)
		if root, err := os.Getwd(); err == nil {
			fmt.Fprint(out, lsp.Detect(root))
		}
		return 0
	}
	if len(args) == 3 && args[0] == "doctor" && args[1] == "--probe" {
		if !lsp.KnownServer(args[2]) {
			fmt.Fprintln(stderr, "unknown server. Run axoncode lsp doctor to list supported servers.")
			return 2
		}
		return tools.ProbeLSP(out, args[2], tools.SandboxMode(app.Settings().Sandbox))
	}
	fmt.Fprintln(stderr, "Usage: axoncode lsp doctor [--probe <server from doctor>]")
	return 2
}

// loadOrEmptyConfig:
//   - 如果 ~/.axoncode/model.yaml 存在 → 读取并返回 (cfg, false, nil)
//   - 不存在 → 返回 (空 cfg, true, nil),TUI 起来后会弹 modal 引导
//
// 读取出错(yaml 格式坏)→ 直接返回 err 让程序退出,不静默吞。
func loadOrEmptyConfig() (*config.Config, bool, error) {
	if !config.Exists() {
		return &config.Config{}, true, nil
	}
	// 老配置里厂商已下线的 model id 就地换成现役 id(静默、无过期 id 则不写文件,见 config.Migrate)。
	// 放在 Load 之前:Load 自己也会在内存里迁移,这一步只是把结果固化到 model.yaml / provider.yaml。
	config.Migrate()
	c, err := config.Load()
	if err != nil {
		return nil, false, err
	}
	return c, false, nil
}

// toAgentConfig 把 config.Config 转成 agent.ModelConfig。
// 空 cfg(首次启动)转出来也是空,TUI 在 modal 关闭前不会发起任何 LLM 调用。
func toAgentConfig(c *config.Config) agent.ModelConfig {
	return agent.ModelConfig{
		Flash: agent.ModelEntry(c.Flash),
		Pro:   agent.ModelEntry(c.Pro),
	}
}

// runExecAndExit 解析 `axoncode exec` 的参数(args = os.Args[2:]),跑非交互执行,然后退出进程。
// 用法:axoncode exec "<任务>";也可从 stdin 管道喂输入。固定 auto 模式、只输出结果,无任何参数。
// 退出码:成功 0;用法错误 2;执行/配置错误 1。
func runExecAndExit(args []string) {
	prompt := strings.TrimSpace(strings.Join(args, " "))

	// stdin 若是管道(非终端),读进来拼到 prompt 后面:prompt 当指令,管道内容当数据。
	if fi, _ := os.Stdin.Stat(); fi != nil && (fi.Mode()&os.ModeCharDevice) == 0 {
		if data, err := io.ReadAll(os.Stdin); err == nil {
			if piped := strings.TrimSpace(string(data)); piped != "" {
				if prompt == "" {
					prompt = piped
				} else {
					prompt = prompt + "\n\n" + piped
				}
			}
		}
	}
	if prompt == "" {
		fmt.Fprintln(os.Stderr, `用法: axoncode exec "<任务>"   (也可通过管道喂输入)`)
		os.Exit(2)
	}

	cfg, needsSetup, err := loadOrEmptyConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
	ac := toAgentConfig(cfg)
	if needsSetup || (ac.Flash.Model == "" && ac.Pro.Model == "") {
		fmt.Fprintln(os.Stderr, "错误: 尚未配置模型 / API key。先运行 `axoncode`(交互式)完成配置,再用 exec。")
		os.Exit(1)
	}

	if err := cli.RunExec(ac, prompt); err != nil {
		fmt.Fprintln(os.Stderr, "\nexec 失败:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

type dashboard interface {
	Done() <-chan error
	Relisten(string, int) (string, error)
	Close()
}

func runInteractive(models agent.ModelConfig, needsSetup bool) error {
	standalone := len(os.Args) > 1 && os.Args[1] == "web"
	if standalone && (needsSetup || models.Flash.Model == "" && models.Pro.Model == "") {
		return fmt.Errorf("请先配置 ~/.axoncode/model.yaml")
	}
	w, err := app.Open(models)
	if err != nil {
		return err
	}
	defer w.Close()
	w.Start()
	var srv dashboard
	var url string
	if standalone || app.WebEnabled() {
		srv, url, err = startWeb(w)
		if err != nil && standalone {
			return err
		}
		if srv != nil {
			defer srv.Close()
			w.Relisten = srv.Relisten
		}
	}
	if standalone {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
		defer cancel()
		fmt.Println(url)
		select {
		case err := <-srv.Done():
			return err
		case <-ctx.Done():
			return nil
		}
	}
	return terminal(w, needsSetup, url)
}

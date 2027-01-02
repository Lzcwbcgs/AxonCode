package tools

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
)

// Model slots available for manual selection.
const (
	RoleFlash = "flash"
	RolePro   = "pro"
)

// Tool 工具定义
type Tool struct {
	Operation      func(map[string]any) (Effect, error)             `json:"-"`
	Name           string                                           `json:"name"`
	Description    string                                           `json:"description"`
	Parameters     ToolParam                                        `json:"parameters"`
	Executor       func(args map[string]any) ToolResult             `json:"-"`
	ExecuteContext func(context.Context, map[string]any) ToolResult `json:"-"`
	ReadOnly       bool                                             `json:"-"`
}

// ToolParam 工具参数 schema（OpenAI function calling 格式）
type ToolParam struct {
	Type       string             `json:"type"`
	Properties map[string]PropDef `json:"properties"`
	Required   []string           `json:"required,omitempty"`
}

// PropDef 参数定义
type PropDef struct {
	Type        string         `json:"type"`
	Description string         `json:"description,omitempty"`
	Items       map[string]any `json:"items,omitempty"`
	Enum        []string       `json:"enum,omitempty"`
}

// ToolResult 调用结果
type ToolResult struct {
	Output  string
	Success bool
}

// OpenAIToolSpec 用于序列化为 OpenAI function calling 协议要求的 JSON。
type OpenAIToolSpec struct {
	Type     string             `json:"type"` // 总是 "function"
	Function OpenAIFunctionSpec `json:"function"`
}

type OpenAIFunctionSpec struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Parameters  ToolParam `json:"-"`
	// RawParameters 非空时直接作为 "parameters" 发送(用于把任意 JSON Schema 原样当工具参数,
	// 如 structured_output 工具——schema 由用户脚本给出,形状任意,ToolParam 表达不了)。
	RawParameters json.RawMessage `json:"-"`
}

// MarshalJSON:RawParameters 非空则原样作 parameters,否则按 ToolParam 序列化(现有工具不变)。
func (f OpenAIFunctionSpec) MarshalJSON() ([]byte, error) {
	params := f.RawParameters
	if len(params) == 0 {
		b, err := json.Marshal(f.Parameters)
		if err != nil {
			return nil, err
		}
		params = b
	}
	return json.Marshal(struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	}{f.Name, f.Description, params})
}

// UnmarshalJSON:与 MarshalJSON 对称。Parameters/RawParameters 都是 json:"-",
// 若无此方法,反序列化(如压缩时从快照还原 specs)会丢掉 parameters,导致
// 重新 marshal 出 {"type":"","properties":null},API 报 "null is not of type object"。
// 这里把 parameters 原样收进 RawParameters,重新 marshal 时逐字节还原,保前缀缓存命中。
func (f *OpenAIFunctionSpec) UnmarshalJSON(data []byte) error {
	var aux struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	f.Name = aux.Name
	f.Description = aux.Description
	f.RawParameters = aux.Parameters
	return nil
}

// descWriteLimitToken 是工具描述里的占位符,渲染成 spec 时替换为当前生效的 Write 上限。
// 为什么要动态:上限随模型窗口自适应(见 SetWriteContentLimit),写死数字会骗到模型 ——
// 而模型只有知道确切字节数才能**事先**把大文件拆好,否则撞上限被拒 = 白生成一遍。
// 对前缀缓存无影响:该值只在启动 / 换模型时变,而换模型本来就会换掉整个缓存前缀。
const descWriteLimitToken = "{{WRITE_LIMIT}}"

// ToOpenAISpec 转换成 OpenAI tools 协议。描述里的占位符在这里渲染成当前实际值。
func (t Tool) ToOpenAISpec() OpenAIToolSpec {
	desc := t.Description
	if strings.Contains(desc, descWriteLimitToken) {
		desc = strings.ReplaceAll(desc, descWriteLimitToken, strconv.Itoa(WriteContentLimit()))
	}
	return OpenAIToolSpec{
		Type: "function",
		Function: OpenAIFunctionSpec{
			Name:        t.Name,
			Description: desc,
			Parameters:  t.Parameters,
		},
	}
}

// Find 按名查找工具，找不到返回 nil。先查静态工具，再兜底查动态注入的 MCP 工具。
func Find(name string) *Tool {
	for i := range Tools {
		if Tools[i].Name == name {
			return &Tools[i]
		}
	}
	return findMCPTool(name)
}

// ParseArgs 把 LLM 返回的 JSON 字符串参数解析成 map。
func ParseArgs(raw string) (map[string]any, error) {
	args := map[string]any{}
	if raw == "" || raw == "null" {
		return args, nil
	}
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, err
	}
	return args, nil
}

// 工具定义列表
var Tools = []Tool{
	{
		Name:        "List",
		Description: "列出指定目录下的文件和子目录。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"path": {Type: "string", Description: "目录路径（绝对或相对路径）"},
			},
			Required: []string{"path"},
		},
		Executor:       ListDir,
		ExecuteContext: listDirContext,
		ReadOnly:       true,
	},
	{
		Name: "CodeGraph",
		Description: "代码图谱:对当前 workspace 做符号级导航,查代码符号(函数/类型/方法)的定义、调用关系、实现者、继承关系，影响范围,要优先于read,glob,grep工具调用。" +
			"\n\n**何时调用**(优先于 Grep):" +
			"\n- 某个函数/类型/方法定义在哪 → op=def" +
			"\n- 谁调用了某函数(改它的影响面)→ op=callers;某函数调用了哪些 → op=callees" +
			"\n- 谁实现了某接口(Go 隐式接口,grep 查不到)→ op=implementers;谁继承/嵌入某类型 → op=subtypes;某类型派生自什么 → op=supertypes" +
			"(注:继承/实现边覆盖 Go 及主流 OOP 语言,空结果会列出已覆盖范围、不代表无关系)" +
			"\n- 改某符号会牵连哪些下游(影响面/blast radius,传递闭包)→ op=impact(可给 depth)" +
			"\n- 谁引用/用到了某个名字 → op=refs" +
			"\n- 查看 LSP 项目候选、匹配理由和服务运行状态 → projects，加 path 可重新匹配单个文件，不启动服务。\n- 精确区分同名符号 → def/refs 加 path+line+name(或 column)，LSP 不可用时给 name 可回退图谱。查编辑后的错误 → diagnostics+path。" +
			"\n- 按名字找符号、或列某类符号 → op=symbols(可加 kind 过滤)" +
			"\n- 看一个文件有哪些符号 → op=outline;它 import 了什么 → op=imports(给 path)" +
			"\n\n**何时不要**:搜的是注释/字符串/任意文本(用 Grep);非代码文件。" +
			"\n\n结果是 `文件:行`(+签名/调用方),已截断分页。注:调用关系按名解析,同名会合并。" +
			"\n支持语言:Go(stdlib 精确)+ TS/JS/Python/Java/Rust/C/C++/C#/Ruby/PHP/Kotlin/Swift/Scala/Dart/Vue/Svelte。HTML/CSS/SCSS/Less 可用 LSP diagnostics 或按行列查询(取决于服务器能力)，不建图；文本搜索用 Grep。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"op":     {Type: "string", Enum: []string{"symbols", "def", "refs", "callers", "callees", "implementers", "subtypes", "supertypes", "impact", "imports", "outline", "reindex", "diagnostics", "projects"}, Description: "操作类型"},
				"name":   {Type: "string", Description: "符号名;def/refs(给行列时可省略)/callers/callees/implementers/subtypes/supertypes/impact 必填,支持 \"Type.Method\" 限定名;symbols 作模糊过滤"},
				"path":   {Type: "string", Description: "相对工作区文件路径，outline/imports/diagnostics 必填；def/refs 指定 path 时优先使用 LSP"},
				"kind":   {Type: "string", Enum: []string{"func", "method", "type", "var", "const", "field"}, Description: "可选,按符号种类过滤"},
				"line":   {Type: "integer", Description: "def/refs 源码行(从 1 开始)，省略时用图谱在 path 中定位唯一的定义"},
				"column": {Type: "integer", Description: "符号所在列(UTF-16，从 1 开始)，省略时 name 须在该行唯一"},
				"depth":  {Type: "integer", Description: "impact 用:传递闭包跳数,默认 3"},
				"max":    {Type: "integer", Description: "最多返回几条,默认 60"},
			},
			Required: []string{"op"},
		},
		Executor:       CodeGraph,
		ExecuteContext: codeGraphContext,
		Operation:      graphEffect,
	},
	{
		Name:        "Read",
		Description: "读取文本文件内容，可选 offset/limit 指定行范围。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"path":   {Type: "string", Description: "文件路径"},
				"offset": {Type: "integer", Description: "起始行号(从1开始)"},
				"limit":  {Type: "integer", Description: "最多读取多少行,默认2000"},
			},
			Required: []string{"path"},
		},
		Executor:       ReadFile,
		ExecuteContext: func(ctx context.Context, args map[string]any) ToolResult { return versions(ctx).readFile(ctx, args) },
		ReadOnly:       true,
	},
	{
		Name: "Write",
		Description: "写入（覆盖）文本文件。父目录会自动创建。覆盖已有文件须先 Read。遇到版本冲突请重新 Read 并合并外部改动。\n\n" +
			"⚠️ 单次 content 上限 " + descWriteLimitToken + " 字节,超过直接拒绝(该上限随模型上下文窗口自适应)。" +
			"预计会超就**别整份写**——先用 Write 写开头一部分,再用 Update 逐段追加余下内容。\n" +
			"另外 content 会整体计入本次输出,一次写太多还可能撞上单次输出上限被截断;" +
			"对话越长、可用输出预算越小,越容易触发,所以拆小总是更稳。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"path":    {Type: "string", Description: "文件路径"},
				"content": {Type: "string", Description: "要写入的全部内容;超大时请分块(见工具说明)"},
			},
			Required: []string{"path", "content"},
		},
		Executor:       WriteFile,
		ExecuteContext: func(ctx context.Context, args map[string]any) ToolResult { return versions(ctx).writeFile(ctx, args) },
		Operation:      Mutation,
	},
	{
		Name: "Update",
		Description: "编辑已有文件:用 old_string 精确匹配要替换的内容,new_string 为替换后的内容。\n\n" +
			"读取或预览后文件变化会拒绝写入，请重新 Read。old_string 必须与文件内容逐字符一致(含缩进 Tab/空格、空行)。\n" +
			"从 Read 输出复制 old_string 时,只复制「│」之后的内容,不包含行号前缀。\n" +
			"选取 3-5 行上下文确保唯一性。若 old_string 出现多次且只想替换一处,加更多上下文让其唯一;\n" +
			"replace_all=true 可替换全部非重叠匹配。空白或缩进容差匹配必须唯一。失败时按提示的范围重新 Read，核对原文后再提交。\n" +
			"同一文件多处修改请用 path + edits 数组，每项仅含 old_string 和 new_string。所有项须在原文精确唯一匹配且互不重叠，整批一次提交。批量模式仅统一换行，不做空白、缩进或转义容错。可用 dry_run=true 仅预览合并 Diff。\n\n" +
			"注意: old_string/new_string 中若有双引号必须转义为 \\\"。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"path":        {Type: "string", Description: "文件路径（绝对或相对路径）"},
				"old_string":  {Type: "string", Description: "要替换的精确文本,需逐字符匹配"},
				"new_string":  {Type: "string", Description: "替换后的文本"},
				"replace_all": {Type: "boolean", Description: "替换所有匹配项,默认 false"},
				"dry_run":     {Type: "boolean", Description: "仅限 edits，预览而不写入"},
				"edits": {Type: "array", Description: "单文件批量替换，不能与顶层单项替换参数混用", Items: map[string]any{
					"type": "object", "additionalProperties": false,
					"properties": map[string]PropDef{"old_string": {Type: "string"}, "new_string": {Type: "string"}},
					"required":   []string{"old_string", "new_string"},
				}},
			},
			Required: []string{"path"},
		},
		Executor:       EditFile,
		ExecuteContext: func(ctx context.Context, args map[string]any) ToolResult { return versions(ctx).editFile(ctx, args) },
		Operation:      updateEffect,
	},
	{
		Name:        "Glob",
		Description: "按 glob 模式查找文件，支持 ** 递归通配，结果按修改时间倒序返回。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"pattern": {Type: "string", Description: "glob 模式，如 **/*.go"},
				"path":    {Type: "string", Description: "搜索根目录（可选）"},
			},
			Required: []string{"pattern"},
		},
		Executor:       GlobFile,
		ExecuteContext: globFileContext,
		ReadOnly:       true,
	},
	{
		Name:        "Grep",
		Description: "在文件中按正则查找匹配行，结果为 path:line:content 格式。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"pattern": {Type: "string", Description: "正则表达式"},
				"path":    {Type: "string", Description: "搜索路径（文件或目录）"},
				"glob":    {Type: "string", Description: "文件名模式过滤，如 *.go"},
			},
			Required: []string{"pattern"},
		},
		Executor:       GrepFile,
		ExecuteContext: grepFileContext,
		ReadOnly:       true,
	},
	{
		Name:        "Tree",
		Description: "以树状结构显示目录。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"path":  {Type: "string", Description: "根目录路径"},
				"depth": {Type: "integer", Description: "最大深度，默认 3"},
			},
		},
		Executor:       FileTree,
		ExecuteContext: fileTreeContext,
		ReadOnly:       true,
	},
	{
		Name: "Bash",
		Description: "在 shell 中执行命令并返回 stdout/stderr。可指定 cwd 与超时秒数(默认 60)。" +
			"\nWrite/Update 因目标在 workspace 外被拒时,由用户确认或自行处理,不要自作主张绕过。" +
			"\n\n**常驻进程**(开发服务器 / watch / daemon,如 npm run dev、vite、python -m http.server、tail -f)" +
			"请传 run_in_background: true，立即返回句柄 id(形如 bash_1)。成功完成本轮后服务可继续运行，工作区关闭时结束。" +
			"用 BashOutput(id) 读输出，用完用 KillBash(id) 结束。后台最多同时保留 16 个命令。" +
			"\n前台命令自动转入后台后仍受原超时和本轮生命周期约束，不要用 & 或 nohup 自行后台化。" +
			"\n前台模式(默认)只用来跑会主动退出的命令:构建 / 单测 / lint / grep / git / ls / 安装依赖 / 一次性脚本。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"command":           {Type: "string", Description: "完整命令行（通过 sh -c 执行）"},
				"cwd":               {Type: "string", Description: "工作目录（可选）"},
				"timeout":           {Type: "integer", Description: "超时秒数，默认 60（含自动转后台，显式后台除外）"},
				"run_in_background": {Type: "boolean", Description: "true 则后台启动常驻进程,立即返回句柄 id,不阻塞;配合 BashOutput / KillBash 使用"},
			},
			Required: []string{"command"},
		},
		Executor:       RunCommand,
		ExecuteContext: RunCommandContext,
		Operation:      Mutation,
	},
	{
		Name:        "BashOutput",
		Description: "读取某个后台进程(Bash run_in_background 启动)自上次读取以来的新输出,并报告其运行/退出状态。用于等待服务就绪、查看日志、确认是否报错。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"id": {Type: "string", Description: "后台进程句柄 id（Bash run_in_background 返回的，形如 bash_1）"},
			},
			Required: []string{"id"},
		},
		Executor: BashOutput,
		ReadOnly: true, // 只读输出,不动文件
	},
	{
		Name:        "KillBash",
		Description: "结束一个后台进程(连同其子进程树),释放端口/资源。常驻服务验证完务必调用,避免孤儿进程堆积。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"id": {Type: "string", Description: "后台进程句柄 id（形如 bash_1）"},
			},
			Required: []string{"id"},
		},
		Executor:  KillBash,
		Operation: Mutation,
	},
	{
		Name: "Search",
		Description: "搜索公开互联网,返回标题/URL/摘要列表。" +
			"\n\n**何时调用**:用户问到时效性强的信息(新闻、版本号、近期事件)、需要最新文档/教程、" +
			"或代码里某个依赖/API 的官方说明你不确定。本工具只是检索摘要,要看完整内容仍需后续访问 URL。" +
			"\n\n**何时不要调用**:用户问的是当前 workspace 的代码细节(用 Read/Grep)、" +
			"通用编程常识、或你已经能给出可靠回答的问题 — 别为了凑 token 滥用搜索。" +
			"\n\n**后端**:Bing HTML 抓取,零配置、无需 API key,国内可用 (cn.bing.com 直连)。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"query":       {Type: "string", Description: "搜索关键词,直接用自然语言或英文都行"},
				"max_results": {Type: "integer", Description: "最多返回几条 (1-15, 默认 5)"},
			},
			Required: []string{"query"},
		},
		Executor: WebSearch,
		ReadOnly: true, // 仅查询,不动本地文件
	},
	{
		Name: "Fetch",
		Description: "抓取单个 URL 的内容,HTML 自动转纯文本(去 script/style/nav,优先抽 main/article)。" +
			"\n\n**何时调用**:" +
			"\n- 用户直接给定 URL 让你读 / 总结 / 评审" +
			"\n- Search 找到 URL 后需要看正文(snippet 不够)" +
			"\n- 跟踪官方文档 / GitHub issue / 技术博客等具体页面" +
			"\n\n**何时别调**:" +
			"\n- 用户问的是 workspace 本地内容 (用 Read)" +
			"\n- 你已经能凭训练数据答好(避免无谓 fetch)" +
			"\n\n输出含 URL/Content-Type/长度元数据 + 正文。超过 max_chars 自动截断。" +
			"\n非 HTML(JSON/Markdown/纯文本)直接返回原文不做处理。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"url":       {Type: "string", Description: "完整 URL,必须以 http:// 或 https:// 开头"},
				"max_chars": {Type: "integer", Description: "输出字符上限 (1-30000, 默认 10000)"},
			},
			Required: []string{"url"},
		},
		Executor: WebFetch,
		ReadOnly: true,
	},
	{
		Name: "Memory",
		Description: "检索当前 workspace 历史对话(跨日期,仅当前 workspace 的 session)。" +
			"\n\n**何时调用**:" +
			"\n- 用户说\"上次\"、\"之前\"、\"以前我们聊过\"等指向过往对话的表达" +
			"\n- 你需要回忆之前讨论过的设计决策、做过的修改、报错的根因" +
			"\n- 任务延续:用户接着之前未完成的事情往下做" +
			"\n\n**怎么用**:你给一组关键词(建议 2-4 个,关键名词/动词,避免停用词)。" +
			"mode=and(默认)要求全部命中、最精准;mode=or 任一命中、召回更广,关键词少且独立时用。" +
			"\n\n命中后返回 [日期 | 时刻 | 角色 | 内容前 400 字]。如果未命中,换近义词或拆短再试。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"keywords": {
					Type:        "array",
					Description: "检索关键词列表,1-6 个",
					Items:       map[string]any{"type": "string"},
				},
				"mode": {
					Type:        "string",
					Description: "and=全部命中(默认),or=任一命中",
					Enum:        []string{"and", "or"},
				},
				"max_results": {Type: "integer", Description: "返回上限 (1-50, 默认 10)"},
			},
			Required: []string{"keywords"},
		},
		Executor: Memory,
		ReadOnly: true,
	},
	{
		Name: "LoadSkill",
		Description: "读取一个 skill 的完整内容。" +
			"当 system prompt 的 Available Skills 列表中，有 skill 的 description 与当前任务匹配时调用。" +
			"同一回合内可连续调用多个相关 skill。" +
			"没有匹配的 skill 时不要调用。" +
			"同一 skill 在本会话内只调用一次。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"name": {Type: "string", Description: "skill 名,从 system prompt 的 Available Skills 列表中选"},
			},
			Required: []string{"name"},
		},
		Executor: LoadSkill,
		ReadOnly: true,
	},
	{
		Name:        "OCR",
		Description: "对本地图片做 OCR 识别,返回图片中的全部文字 (基于 PaddleOCR PP-OCRv5,支持中英文)。**仅当对话里给的是图片文件路径、而你无法直接看到这张图时**才调用本工具(供不支持视觉的模型读图)。**如果图片已经直接内联显示在消息里(你能看到图),绝对不要调用本工具,直接看图作答即可。** path 必须用消息里直接给你的那条图片路径原样传入;绝不要自己去文件系统里搜索、ls 或猜测图片文件。首次调用会自动下载 ~37MB 模型,后续秒级响应。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"path": {Type: "string", Description: "图片的本地文件路径,支持 PNG/JPEG/GIF;直接用消息里给出的那条路径,不要自己搜索或猜测"},
			},
			Required: []string{"path"},
		},
		Executor: ImgOCR,
		ReadOnly: true, // 仅读取本地图片,不修改任何东西
	},
	{
		Name: "CreatePlan",
		Description: "把任务拆解成多个步骤的 DAG 执行。\n\n" +
			"**何时调用**:\n" +
			"- 用户明确要求规划\n" +
			"- 开发/重构/修复复杂业务时\n\n" +
			"**并发原则**: 默认不写 depends_on，只有某步骤确实必须等另一步完成才加。优先并发，而非串行。\n\n" +
			"**执行 & 返回值**: 按 DAG 依赖关系并发执行所有节点,返回每个节点的执行汇总(每行一个节点 + 状态 + 简短结果)。拿到汇总后只需给用户写一段简洁的最终总结,不要再做实际工作(状态由 axoncode 自维护)。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"plans": {
					Type:        "array",
					Description: "顶层规划节点列表。每项含 id(plan1, plan2 ...)、title、可选 depends_on。",
					Items: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":         map[string]any{"type": "string", "description": "plan1, plan2 ..."},
							"title":      map[string]any{"type": "string", "description": "一句话说明这一步做什么"},
							"depends_on": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "依赖的其他 plan id;无依赖留空(允许并发)"},
						},
						"required": []string{"id", "title"},
					},
				},
			},
			Required: []string{"plans"},
		},
		Executor: CreatePlan,
		ReadOnly: true, // 仅做规划登记,不动文件
	},
	{
		Name: "UpdatePlanStatus",
		Description: "更新某个 plan 节点的执行状态。每开始一个 plan 前调用一次(status=running),完成或失败时再调一次(status=done/failed)。summary 是可选的一段简短结论。" +
			"axoncode 用这些状态实时驱动右栏 Current Plan 区的显示。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"id":      {Type: "string", Description: "plan 的 id,如 plan1"},
				"status":  {Type: "string", Enum: []string{"pending", "running", "done", "failed", "blocked"}, Description: "新状态"},
				"summary": {Type: "string", Description: "可选,完成/失败时一段简短的结论或错误描述"},
			},
			Required: []string{"id", "status"},
		},
		Executor: UpdatePlanStatus,
		ReadOnly: true,
		// 主要给 CreatePlan 拆出的 DAG 子 agent 写中间状态(实际被吞,以 scheduler 为准)。
		// 主对话用 Todo 维护可见清单、不靠它;但不再按角色隐藏(各角色工具表一致,保前缀缓存),
		// 主 agent 真调了也只是发一条 TaskStatusMsg,apply 找不到 id 会静默忽略,无害。
	},
	{
		Name: "Todo",
		Description: "维护一个对用户可见的待办清单,展示并随进度勾选——这是给用户的进度透明度,不派子 agent、你自己一步步执行。\n\n" +
			"**何时用**:任务有 ≥3 个有先后顺序的步骤、值得让用户看到进度(从零搭应用、跨多文件改动、调试修复链路)。开工前先列出全部步骤,然后每开始/完成一步就重发整张清单更新状态。\n\n" +
			"**何时不用**:单步或简单任务(直接做);真正可并行、互相独立的扇出任务用 CreatePlan(那会派并发子 agent),搭一个连贯的应用不要用 CreatePlan。\n\n" +
			"**用法(全量快照)**:每次调用都传完整 todos 列表,每项含 content + status。新增 / 标记进行中 / 完成 / 调整,都重发整张表(不是增量)。同一时刻最多一项 in_progress。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"todos": {
					Type:        "array",
					Description: "完整的待办列表(全量快照,按执行顺序排列)。",
					Items: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"content": map[string]any{"type": "string", "description": "这一步做什么(一句话)"},
							"status":  map[string]any{"type": "string", "enum": []string{"pending", "in_progress", "completed"}, "description": "pending=未开始 / in_progress=进行中 / completed=已完成"},
						},
						"required": []string{"content", "status"},
					},
				},
			},
			Required: []string{"todos"},
		},
		// Executor 为 nil:在 agent/llm.go 工具循环里被拦截,转成 PlanCreatedMsg 更新 UI,
		// 不走默认 Executor、不派子 agent。
		Executor: nil,
		ReadOnly: true,
		// Roles 留空 = 所有角色可见;子 agent 由其系统提示词禁止使用(同 CreatePlan)。
	},
	{
		Name: "Workflow",
		Description: "创建 / 运行 / 列出可复用的 workflow(用 JavaScript 编排多个子 agent 的固定流程)。\n\n" +
			"**何时用**:用户想把一套多步、可复用、会重复跑的多子-agent 流程固化下来(多视角审查、扇出研究、流水线、对抗验证等)。一次性简单任务别用。\n\n" +
			"**action**:\n" +
			"  • `create` — 保存一个新 workflow,需 `saveAs`(kebab-case 名)+ `script`(完整 JS 源码)。写脚本前先遵循 `creating-workflows` 技能了解格式与 API(parallel 才有并发)。\n" +
			"  • `run` — 运行,需 `name`,可选 `args`。**运行前会请用户确认**。\n" +
			"  • `list` — 列出可用 workflow。\n\n" +
			"不要用 Write 工具手写 workflow 文件,统一走本工具的 create。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"action": {Type: "string", Enum: []string{"create", "run", "list"}, Description: "要执行的操作"},
				"name":   {Type: "string", Description: "run:要运行的 workflow 名"},
				"saveAs": {Type: "string", Description: "create:保存名(kebab-case,需等于脚本 meta.name)"},
				"script": {Type: "string", Description: "create:完整的 workflow JavaScript 源码"},
				"args":   {Type: "string", Description: "run:可选参数(JSON 对象或 key=value)"},
			},
			Required: []string{"action"},
		},
		// Executor 为 nil:在 agent/llm.go 工具循环里被拦截(handleWorkflowTool);
		// run 动作还会触发跑前确认。子 agent 不该用本工具,靠系统提示词禁止 + nil 兜底。
		Executor:  nil,
		Operation: workflowEffect,
	},
	{
		Name: "Explore",
		Description: "派一个只读的「探索」子 agent 去大范围搜索/定位,它在自己的独立上下文里翻查,只把**结论**回给你——大量原文噪音不会进你的上下文。能探两类目标:\n" +
			"  • 本地代码库:跨多文件 Grep/Glob/Read/CodeGraph 定位,带回相关位置 file:line + 关键发现。\n" +
			"  • 外部仓库/网页:用 Search + Fetch 抓 GitHub 仓库主页/README/raw 源码/文档,搞清一个外部项目或链接是干嘛的、怎么用、关键实现在哪,带回用途/关键事实 + 来源链接。\n\n" +
			"**何时用**:回答问题需要**跨多个未知位置、多轮搜索才能定位**时。例如:\"本项目在哪里处理 X / Y 涉及哪些文件 / Z 的调用链\";\"调查某个 GitHub 仓库/网页是干嘛的、它的某功能怎么实现\"。会话已经很长、不想把几十个文件或几页网页塞进当前上下文时,尤其该用它。\n\n" +
			"**何时不用**:你已经知道确切的文件或符号——直接用 Read / Grep / CodeGraph 更快更省;只抓一个已知 URL 用 Fetch 即可。它每次是独立上下文(不命中你当前会话缓存),**只在真的需要大范围探索时叫它**,别替代单次搜索/抓取。\n\n" +
			"**用法**:task 写清楚要查什么、要带回什么结论(越具体越省事);可选 thoroughness 控制深度。它只读(不改文件、不执行命令),完成后返回一段精炼结论。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"task":         {Type: "string", Description: "要探索的问题 / 要定位的东西 / 期望带回的结论(尽量具体,例如\"找出鉴权中间件在哪定义、被哪些路由用到,带回 file:line\";或\"调查 github.com/x/y 是什么项目、核心功能怎么实现\")"},
				"thoroughness": {Type: "string", Enum: []string{"quick", "medium", "thorough"}, Description: "探索深度:quick=基本搜索够用就停 / medium=适度展开(默认) / thorough=多位置多措辞全面排查。越深越慢越费,按需选。"},
			},
			Required: []string{"task"},
		},
		// Executor 为 nil:在 agent/llm.go 工具循环里被拦截,派只读探索子 agent(runExplore)。
		// 子 agent 自己的工具集里不含 Explore(防递归套娃),见 agent/explore.go。
		Executor: nil,
		ReadOnly: true,
	},
	{
		Name: "AskUser",
		Description: "向用户发起一道或多道选择题,在终端弹窗里让用户直接勾选(单选/多选),用户选完把结果回传给你——比让用户敲一长串文字省事得多。\n\n" +
			"**何时用**:需求确认(可一次列多个需求点,每个给几个选项)、在有限且明确的取舍里让用户拍板(技术选型、是否包含某功能、A/B 方案二选一)。\n\n" +
			"**何时不用**:开放性问题、需要用户自由表达或填具体内容(路径/命名/数值)的场景——那些仍用普通文字提问。别把每句话都做成弹窗。\n\n" +
			"**用法**:questions 数组,每题含 question(题面)+ options(2~6 个选项,各有 label;value 省略则等于 label)+ 可选 multiple(true=多选,默认单选)。用户取消时本工具返回失败,届时改用普通对话继续。\n\n" +
			"**注意**:每题末尾由界面自动附一个「其他」自由输入行,**你不要自己再加**一个叫\"其他/自定义/Other\"的选项。用户在那里写的原话会作为一个普通答案值出现在 selected 里 —— 所以 selected 中可能出现你没给过的字符串,那就是用户的自由作答,照它办。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"questions": {
					Type:        "array",
					Description: "选择题列表,可一次问多道(如多个需求点的确认)。",
					Items: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"question": map[string]any{"type": "string", "description": "题面/需求点描述"},
							"multiple": map[string]any{"type": "boolean", "description": "是否多选;省略=单选"},
							"options": map[string]any{
								"type":        "array",
								"description": "2~6 个候选项",
								"items": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"label": map[string]any{"type": "string", "description": "显示给用户的文字"},
										"value": map[string]any{"type": "string", "description": "选中后回传给你的标识;省略则等于 label"},
									},
									"required": []string{"label"},
								},
							},
						},
						"required": []string{"question", "options"},
					},
				},
			},
			Required: []string{"questions"},
		},
		// Executor 为 nil:在 agent/llm.go 工具循环里被拦截,弹 TUI 选择框、阻塞等用户选完再回传。
		Executor: nil,
		ReadOnly: true,
	},
	{
		Name: "Remember",
		Description: "把用户的**持久性**偏好 / 约定写入记忆文件(AGENTS.md),下次启动 / 新对话时自动注入,长期生效。\n\n" +
			"**何时用**:用户表达跨轮、长期有效的偏好或约定时(措辞如「以后都…」「记住…」「不要再…」「我习惯…」「这个项目用…」)。写完向用户确认记了什么、记到哪一级。\n\n" +
			"**何时不用**:一次性指令、显而易见的事、代码/配置本身已表达的——这些别记,免得污染记忆。\n\n" +
			"**scope 判定**:与「人 / 工作习惯」相关、跨项目都成立 → global(写 ~/.axoncode/AGENTS.md);与「这个代码库 / 技术栈 / 目录规范」相关、仅本仓库成立 → project(写 <workspace>/AGENTS.md)。判据:这条偏好**依不依赖当前代码库**——依赖=project,不依赖=global。拿不准就先用 AskUser 问用户记成哪一级。\n\n" +
			"content 写成一句清晰、可执行的偏好(简洁,别长篇)。",
		Parameters: ToolParam{
			Type: "object",
			Properties: map[string]PropDef{
				"scope":   {Type: "string", Enum: []string{"global", "project"}, Description: "global=全局(所有项目)/ project=仅当前项目"},
				"content": {Type: "string", Description: "要记住的偏好,一句话"},
			},
			Required: []string{"scope", "content"},
		},
		// Executor 为 nil:在 agent/llm.go 工具循环里拦截(需要 workspace 解析项目级路径)。
		Executor:  nil,
		Operation: Mutation,
	},
}

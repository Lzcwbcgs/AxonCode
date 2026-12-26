package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"axoncode/app"
	"axoncode/mcp"
)

// Server 是本地 web dashboard 的 HTTP 服务。默认绑 127.0.0.1(仅本机),带随机 token 防未授权访问。
// 可由调用方指定绑定地址(如 0.0.0.0)对外暴露 —— 见 Listen 的安全说明。
type Server struct {
	mu     sync.Mutex
	skills *app.Skills
	hub    *Hub
	token  string
	ln     net.Listener
	srv    *http.Server

	// 回调:浏览器提交输入 / review 确认时触发。由调用方注入。
	OnInput     func(text string)
	OnReview    func(id uint64, approve bool) bool
	OnAskAnswer func(id uint64, answer string) bool
	OnInterrupt func() // 浏览器点"停止":中断当前执行(等价终端 Esc)

	// OnListFiles 返回工作区文件相对路径列表,供前端 @ 文件选择器使用。由调用方注入
	OnListFiles func() []string

	// 控制操作由 Bind 连接到应用服务。
	OnNewSession     func()                 // 新建会话(/new)
	OnSwitchSession  func(id string)        // 切换会话(/sessions 点击)
	OnRenameSession  func(id, title string) // 重命名会话
	OnDeleteSession  func(id string)        // 删除会话
	OnSetModel       func(role string)      // 路由 auto/flash/pro
	OnSetMode        func(mode string)      // 权限模式 plan/auto/review
	OnSetSandbox     func(mode string)      // 沙箱 off/native/docker
	OnSetWorkingMode func(mode string)      // 工作模式 karpathy/openspec/superpowers
	OnSetLang        func(lang string)      // 界面语言 zh/en

	// 左栏操作:压缩会话 / MCP 增删(均需动 live agent 状态,经回调注入)。
	OnCompact   func()                     // 手动压缩当前会话(等价 /compact)
	OnMcpAdd    func(cfg mcp.ServerConfig) // 添加 MCP server 并连接
	OnMcpDelete func(name string)          // 删除 MCP server 并断连
}

// NewServer 创建 Server,token 先随机兜底(可被 SetToken 覆盖成 session 固定令牌)。
func NewServer(hub *Hub) *Server {
	return &Server{skills: &app.Skills{}, hub: hub, token: randomToken()}
}

// SetToken 用一个固定令牌覆盖随机令牌(空串忽略)。须在 Listen 前调用,返回的 URL 才带该令牌。
// 给启动入口 注入 session 级固定 token 用,保证同一 workspace 的访问 URL 跨重启稳定。
func (s *Server) SetToken(t string) {
	if t != "" {
		s.token = t
	}
}

// Listen 在 host:port 上监听(host 空 => 127.0.0.1,仅本机;port=0 => 随机空闲端口),
// 返回带 token 的访问 URL。
//
// 安全:该面板可向 agent 注入输入、批准工具调用、关沙箱 —— 等价于在本机执行代码,且为明文 HTTP、
// 令牌在 URL 里。host 设成 0.0.0.0 或某网卡 IP 会把它暴露到局域网/公网,仅应在可信网络这么做。
// 默认 127.0.0.1 不对外。
func (s *Server) Listen(host string, port int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listen(host, port)
}

func (s *Server) listen(host string, port int) (string, error) {
	if host == "" {
		host = "127.0.0.1"
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return "", err
	}
	s.ln = ln
	actual := ln.Addr().(*net.TCPAddr).Port
	return fmt.Sprintf("http://%s/?t=%s", net.JoinHostPort(displayHost(host), strconv.Itoa(actual)), s.token), nil
}

// displayHost 把绑定地址转成给用户点击的 URL host:通配地址(0.0.0.0 / ::)解析成本机第一个
// 非回环 IPv4(便于局域网设备直接访问),其余原样返回。
func displayHost(bind string) string {
	if bind == "0.0.0.0" || bind == "::" {
		return localIP()
	}
	return bind
}

// localIP 返回本机一个可用于访问 URL 的 IPv4:优先用默认路由出口地址(对多网卡最准——
// 多张真实网卡时取到的是默认路由那张,正是 LAN 设备访问本机该用的地址),探测失败再退用
// selectHostIP(枚举网卡挑第一个非链路本地);都没有则 127.0.0.1。
// 仅用于 URL 回显,不影响实际监听(已绑在 0.0.0.0 所有接口)。
func localIP() string {
	if ip, ok := outboundIP(func() (net.Conn, error) {
		// UDP "连接"不发真实流量,只让内核做路由查找,返回的 LocalAddr 即出口网卡地址。
		return net.Dial("udp", "8.8.8.8:80")
	}); ok {
		return ip
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "127.0.0.1"
	}
	return selectHostIP(addrs)
}

// outboundIP 通过 dial 到一个外部地址来获取本机默认路由出口的本地 IP。dial 注入便于测试
// (无需真实网络)。成功且出口为合法非回环 IPv4 时返回 (ip, true);否则 ("", false),交由调用方回退。
// 出口 IP 即便为链路本地也信任(说明默认路由真在那张卡上),不再额外过滤。
func outboundIP(dial func() (net.Conn, error)) (string, bool) {
	conn, err := dial()
	if err != nil {
		return "", false
	}
	defer conn.Close()
	udp, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return "", false
	}
	ip := udp.IP
	if ip == nil || ip.IsLoopback() || ip.To4() == nil {
		return "", false
	}
	return ip.String(), true
}

// selectHostIP 从一组接口地址里挑一个适合回显给用户的 IPv4:优先非链路本地地址
// (192.168/10/172.16-31 等),没有则退用链路本地(169.254.x.x),再没有则 127.0.0.1。
// 抽成纯函数便于注入合成地址做单元测试。
func selectHostIP(addrs []net.Addr) string {
	var linkLocal string
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok || ipnet.IP.IsLoopback() || ipnet.IP.To4() == nil {
			continue
		}
		if ipnet.IP.IsLinkLocalUnicast() { // 覆盖 169.254.0.0/16(及 fe80::/10)
			if linkLocal == "" {
				linkLocal = ipnet.IP.String()
			}
			continue
		}
		return ipnet.IP.String()
	}
	if linkLocal != "" {
		return linkLocal
	}
	return "127.0.0.1"
}

// Relisten binds first so a port conflict leaves the existing URL usable.
func (s *Server) Relisten(host string, port int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, previous := s.ln, s.srv
	if old != nil && port != 0 {
		addr := old.Addr().(*net.TCPAddr)
		if addr.Port == port && (host == addr.IP.String() || host == "localhost" && addr.IP.IsLoopback() || host == "" && addr.IP.String() == "127.0.0.1") {
			return fmt.Sprintf("http://%s/?t=%s", net.JoinHostPort(displayHost(addr.IP.String()), strconv.Itoa(port)), s.token), nil
		}
	}
	url, err := s.listen(host, port)
	if err != nil {
		return "", err
	}
	if previous != nil {
		_ = previous.Close()
	}
	if old != nil {
		_ = old.Close()
	}
	s.srv = s.httpServer()
	go serve(s.srv, s.ln)
	return url, nil
}

func (s *Server) Serve() error {
	s.mu.Lock()
	if s.ln == nil || s.srv != nil {
		s.mu.Unlock()
		return nil
	}
	s.srv = s.httpServer()
	srv, ln := s.srv, s.ln
	s.mu.Unlock()
	return serve(srv, ln)
}

func (s *Server) httpServer() *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/events", s.handleEvents)
	mux.HandleFunc("/api/input", s.handleInput)
	mux.HandleFunc("/api/review", s.handleReview)
	mux.HandleFunc("/api/ask-answer", s.handleAskAnswer)
	mux.HandleFunc("/api/interrupt", s.handleInterrupt)
	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/files", s.handleFiles)
	mux.HandleFunc("/api/new", s.handleNew)
	mux.HandleFunc("/api/switch", s.handleSwitch)
	mux.HandleFunc("/api/session-rename", s.handleSessionRename)
	mux.HandleFunc("/api/session-delete", s.handleSessionDelete)
	mux.HandleFunc("/api/model", s.handleModel)
	mux.HandleFunc("/api/mode", s.handleMode)
	mux.HandleFunc("/api/sandbox", s.handleSandbox)
	mux.HandleFunc("/api/workingmode", s.handleWorkingMode)
	mux.HandleFunc("/api/lang", s.handleLang)
	// 左栏操作:压缩会话 / MCP 管理 / Skill 管理
	mux.HandleFunc("/api/compact", s.handleCompact)
	mux.HandleFunc("/api/mcp-list", s.handleMcpList)
	mux.HandleFunc("/api/mcp-add", s.handleMcpAdd)
	mux.HandleFunc("/api/mcp-delete", s.handleMcpDelete)
	mux.HandleFunc("/api/skill-list", s.handleSkillList)
	mux.HandleFunc("/api/skill-search", s.handleSkillSearch)
	mux.HandleFunc("/api/skill-install", s.handleSkillInstall)
	mux.HandleFunc("/api/skill-install-source", s.handleSkillInstallSource)
	mux.HandleFunc("/api/skill-delete", s.handleSkillDelete)
	return &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
}

func serve(srv *http.Server, ln net.Listener) error {
	err := srv.Serve(ln)
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

// Close 关闭服务。
func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.srv != nil {
		_ = s.srv.Close()
	}
	if s.ln != nil {
		_ = s.ln.Close()
	}
	s.srv = nil
	s.ln = nil
}

func randomToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "axoncode" // 极端兜底,实际 crypto/rand 不会失败
	}
	return hex.EncodeToString(b)
}

// authed 校验请求是否带正确 token(query ?t= 或 cookie)。
func (s *Server) authed(r *http.Request) bool {
	if r.URL.Query().Get("t") == s.token {
		return true
	}
	if c, err := r.Cookie("axoncode_token"); err == nil && c.Value == s.token {
		return true
	}
	return false
}

// 浏览器写请求必须同源。无 Origin 的非浏览器客户端须显式传 ?t=，
// 不能仅凭自动附带的 Cookie 写入。
func (s *Server) validWriteOrigin(r *http.Request) bool {
	sites := r.Header.Values("Sec-Fetch-Site")
	if len(sites) > 1 || len(sites) == 1 && sites[0] != "same-origin" {
		return false
	}
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return len(sites) == 0 && r.URL.Query().Get("t") == s.token
	}
	if len(origins) != 1 || !strings.EqualFold(origins[0], "http://"+r.Host) {
		return false
	}
	// 用本次连接的实际目的地址约束 Host，兼容通配监听和 Relisten。
	local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if !ok {
		return false
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil && local.Port == 80 {
		host, port, err = net.SplitHostPort(r.Host + ":80")
	}
	if err != nil || port != strconv.Itoa(local.Port) {
		return false
	}
	return net.ParseIP(host).Equal(local.IP) || local.IP.IsLoopback() && strings.EqualFold(host, "localhost")
}

// readPost 在业务回调前统一验证凭据、来源和请求格式。无参数时也提交 {}。
func readPost[T any](s *Server, w http.ResponseWriter, r *http.Request, body *T) bool {
	if r.Method != http.MethodPost || !s.authed(r) || !s.validWriteOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
		http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
		return false
	}
	// 解码到指针以区分 null 和空对象，并拒绝尾随内容。
	dec := json.NewDecoder(r.Body)
	if dec.Decode(&body) != nil || body == nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		http.Error(w, "bad request", http.StatusBadRequest)
		return false
	}
	return true
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if !s.authed(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	// 首次带 token 访问 → 种 cookie,后续 API 请求免带 ?t=。
	if r.URL.Query().Get("t") == s.token {
		http.SetCookie(w, &http.Cookie{
			Name: "axoncode_token", Value: s.token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
		})
	}
	// 禁止浏览器缓存内嵌静态资源 —— go:embed 文件 modtime 为零值,否则浏览器会一直用旧的
	// app.js/css,axoncode 升级后前端不更新(用户曾遇到改了算法但页面还是旧逻辑)。
	w.Header().Set("Cache-Control", "no-store")
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		http.Error(w, "embed error", http.StatusInternalServerError)
		return
	}
	http.FileServer(http.FS(sub)).ServeHTTP(w, r)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if !s.authed(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, snap, unsub := s.hub.Subscribe()
	defer unsub()

	writeSSE(w, "snapshot", snap)
	flusher.Flush()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return // hub 关闭了该客户端(慢消费者),浏览器会自动重连
			}
			writeSSE(w, "delta", ev)
			flusher.Flush()
		}
	}
}

func writeSSE(w http.ResponseWriter, event string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
}

func (s *Server) handleInput(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
	}
	if !readPost(s, w, r, &body) {
		return
	}
	if s.OnInput != nil && body.Text != "" {
		s.OnInput(body.Text)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleReview(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RequestID uint64 `json:"requestId"`
		Approve   bool   `json:"approve"`
	}
	if !readPost(s, w, r, &body) {
		return
	}
	if s.OnReview == nil || !s.OnReview(body.RequestID, body.Approve) {
		http.Error(w, "review request is no longer pending", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleAskAnswer 接收浏览器对 AskUser 选择题的作答(answer 为答案 JSON 字符串)。
func (s *Server) handleAskAnswer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RequestID uint64 `json:"requestId"`
		Answer    string `json:"answer"`
	}
	if !readPost(s, w, r, &body) {
		return
	}
	if s.OnAskAnswer == nil || !s.OnAskAnswer(body.RequestID, body.Answer) {
		http.Error(w, "question is no longer pending", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleInterrupt 接收浏览器的"停止"请求,中断当前执行(提交空对象)。
func (s *Server) handleInterrupt(w http.ResponseWriter, r *http.Request) {
	if !readPost(s, w, r, &struct{}{}) {
		return
	}
	if s.OnInterrupt != nil {
		s.OnInterrupt()
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleCompact 触发手动压缩当前会话(提交空对象),经回调回注 TUI。
func (s *Server) handleCompact(w http.ResponseWriter, r *http.Request) {
	if !readPost(s, w, r, &struct{}{}) {
		return
	}
	if s.OnCompact != nil {
		s.OnCompact()
	}
	w.WriteHeader(http.StatusNoContent)
}

// mcpItem 是给前端的 MCP server 列表项(从 ~/.axoncode/mcp.json 读)。
type mcpItem struct {
	Name      string `json:"name"`
	Transport string `json:"transport"` // stdio | http
	Detail    string `json:"detail"`    // command [args] 或 url
}

// handleMcpList 返回已配置的 MCP server 列表(GET)。
func (s *Server) handleMcpList(w http.ResponseWriter, r *http.Request) {
	if !s.authed(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	cfgs, _ := mcp.LoadConfig()
	out := make([]mcpItem, 0, len(cfgs))
	for _, c := range cfgs {
		it := mcpItem{Name: c.Name, Transport: "stdio", Detail: strings.TrimSpace(c.Command + " " + strings.Join(c.Args, " "))}
		if c.URL != "" {
			it.Transport = "http"
			it.Detail = c.URL
		}
		out = append(out, it)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// handleMcpAdd 添加 MCP server。body: {name, command, args(空格分隔), url}。stdio 与 http 二选一。
func (s *Server) handleMcpAdd(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name    string `json:"name"`
		Command string `json:"command"`
		Args    string `json:"args"`
		URL     string `json:"url"`
	}
	if !readPost(s, w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || (strings.TrimSpace(body.Command) == "" && strings.TrimSpace(body.URL) == "") {
		http.Error(w, "需要 name 且 command 或 url 至少其一", http.StatusBadRequest)
		return
	}
	cfg := mcp.ServerConfig{Name: name}
	if u := strings.TrimSpace(body.URL); u != "" {
		cfg.URL = u
	} else {
		cfg.Command = strings.TrimSpace(body.Command)
		if a := strings.Fields(body.Args); len(a) > 0 {
			cfg.Args = a
		}
	}
	if s.OnMcpAdd != nil {
		s.OnMcpAdd(cfg)
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleMcpDelete 删除 MCP server。body: {name}。
func (s *Server) handleMcpDelete(w http.ResponseWriter, r *http.Request) {
	s.postField(w, r, "name", func(name string) {
		if s.OnMcpDelete != nil && name != "" {
			s.OnMcpDelete(name)
		}
	})
}

// skillItem 是给前端的已装 skill 列表项。Builtin=true 的内置 skill 不可删。
type skillItem struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Builtin     bool   `json:"builtin"`
}

// handleSkillList 返回已安装的 skill 列表(GET);标注哪些是内置(不可删)。
func (s *Server) handleSkillList(w http.ResponseWriter, r *http.Request) {
	if !s.authed(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	metas, err := s.skills.Installed()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	out := make([]skillItem, 0, len(metas))
	for _, m := range metas {
		out = append(out, skillItem{Name: m.Name, Description: m.Description, Builtin: s.skills.Builtin(m.Name)})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// handleSkillInstall 从 GitHub URL / 本地路径安装 skill(同步,可能耗时几秒)。
// catalog 每轮重建,装完下一轮自动可见,无需回注 TUI。
func (s *Server) handleSkillInstall(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Src string `json:"src"`
	}
	if !readPost(s, w, r, &body) {
		return
	}
	src := strings.TrimSpace(body.Src)
	resp := map[string]any{"ok": true}
	if src == "" {
		resp = map[string]any{"ok": false, "error": "src 为空"}
	} else if name, err := s.skills.Install(src); err != nil {
		resp = map[string]any{"ok": false, "error": err.Error()}
	} else {
		resp = map[string]any{"ok": true, "name": name}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// skillSearchItem 是 Clawhub 搜索结果项。
type skillSearchItem struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Author      string `json:"author"`
	Stars       int    `json:"stars"`
	Downloads   int    `json:"downloads"`
	SourceID    string `json:"sourceId"`
	RemoteRef   string `json:"remoteRef"`
}

// handleSkillSearch 从 Clawhub 搜索 skill。body: {query}。
func (s *Server) handleSkillSearch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Query string `json:"query"`
	}
	if !readPost(s, w, r, &body) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	w.Header().Set("Content-Type", "application/json")
	infos, err := s.skills.Search(ctx, body.Query)
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error(), "results": []skillSearchItem{}})
		return
	}
	out := make([]skillSearchItem, 0, len(infos))
	for _, i := range infos {
		out = append(out, skillSearchItem{
			Name: i.Name, Description: i.Description, Author: i.Author,
			Stars: i.Stars, Downloads: i.Downloads, SourceID: i.SourceID, RemoteRef: i.RemoteRef,
		})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"results": out})
}

// handleSkillInstallSource 安装一个搜索结果(Clawhub)。body: {sourceId, remoteRef}。
func (s *Server) handleSkillInstallSource(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SourceID  string `json:"sourceId"`
		RemoteRef string `json:"remoteRef"`
	}
	if !readPost(s, w, r, &body) {
		return
	}
	sourceID := strings.TrimSpace(body.SourceID)

	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	w.Header().Set("Content-Type", "application/json")
	if name, err := s.skills.InstallSource(ctx, sourceID, strings.TrimSpace(body.RemoteRef)); err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
	} else {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "name": name})
	}
}

// handleSkillDelete 删除已安装 skill(直接改磁盘,下一轮 catalog 重建生效)。
// 内置 skill 不允许删除(后端兜底,即使前端被绕过)。
func (s *Server) handleSkillDelete(w http.ResponseWriter, r *http.Request) {
	s.postField(w, r, "name", func(name string) {
		name = strings.TrimSpace(name)
		if name != "" {
			if err := s.skills.Delete(name); err != nil {
				s.hub.Broadcast(Event{Kind: "notice", Text: err.Error()})
			}
		}
	})
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	if !s.authed(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.hub.SnapshotCopy())
}

// handleFiles 返回工作区文件相对路径列表(JSON 数组),供前端 @ 文件选择器过滤。
func (s *Server) handleFiles(w http.ResponseWriter, r *http.Request) {
	if !s.authed(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var files []string
	if s.OnListFiles != nil {
		files = s.OnListFiles()
	}
	if files == nil {
		files = []string{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(files)
}

// postField 是控制类 POST 端点的公共骨架:校验 auth + method,解析 body 里的 field 字段,
// 调回调。field 为空字符串时表示无需参数(如新建会话),cb 直接调。
func (s *Server) postField(w http.ResponseWriter, r *http.Request, field string, cb func(string)) {
	var body map[string]string
	if !readPost(s, w, r, &body) {
		return
	}
	if cb != nil {
		cb(body[field])
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleNew(w http.ResponseWriter, r *http.Request) {
	s.postField(w, r, "", func(string) {
		if s.OnNewSession != nil {
			s.OnNewSession()
		}
	})
}

func (s *Server) handleSwitch(w http.ResponseWriter, r *http.Request) {
	s.postField(w, r, "id", func(id string) {
		if s.OnSwitchSession != nil && id != "" {
			s.OnSwitchSession(id)
		}
	})
}

func (s *Server) handleSessionRename(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	}
	if !readPost(s, w, r, &body) {
		return
	}
	if s.OnRenameSession != nil && body.ID != "" {
		s.OnRenameSession(body.ID, body.Title)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSessionDelete(w http.ResponseWriter, r *http.Request) {
	s.postField(w, r, "id", func(id string) {
		if s.OnDeleteSession != nil && id != "" {
			s.OnDeleteSession(id)
		}
	})
}

func (s *Server) handleLang(w http.ResponseWriter, r *http.Request) {
	s.postField(w, r, "lang", func(lang string) {
		if s.OnSetLang != nil && lang != "" {
			s.OnSetLang(lang)
		}
	})
}

func (s *Server) handleModel(w http.ResponseWriter, r *http.Request) {
	s.postField(w, r, "role", func(role string) {
		if s.OnSetModel != nil && role != "" {
			s.OnSetModel(role)
		}
	})
}

func (s *Server) handleMode(w http.ResponseWriter, r *http.Request) {
	s.postField(w, r, "mode", func(m string) {
		if s.OnSetMode != nil && m != "" {
			s.OnSetMode(m)
		}
	})
}

func (s *Server) handleSandbox(w http.ResponseWriter, r *http.Request) {
	s.postField(w, r, "mode", func(m string) {
		if s.OnSetSandbox != nil && m != "" {
			s.OnSetSandbox(m)
		}
	})
}

func (s *Server) handleWorkingMode(w http.ResponseWriter, r *http.Request) {
	s.postField(w, r, "mode", func(m string) {
		if s.OnSetWorkingMode != nil && m != "" {
			s.OnSetWorkingMode(m)
		}
	})
}

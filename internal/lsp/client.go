package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"axoncode/internal/proctree"

	"github.com/sourcegraph/jsonrpc2"
)

type object = map[string]any
type position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}
type span struct{ Start position }
type location struct {
	URI                  string
	Range                span
	TargetURI            string
	TargetSelectionRange span
}
type diagnostic struct {
	Range    span
	Severity int
	Message  string
}
type publication struct {
	URI         string
	Version     *int
	Diagnostics []diagnostic
}

type pipes struct {
	io.ReadCloser
	io.WriteCloser
}

func (p pipes) Close() error { return errors.Join(p.WriteCloser.Close(), p.ReadCloser.Close()) }

type client struct {
	release         func()
	cmd             *exec.Cmd
	conn            *jsonrpc2.Conn
	root, workspace string
	dataDir         string
	pull            bool
	uri             string
	version         int
	tree            proctree.Tree
	killOnce        sync.Once
	killTree        func(*exec.Cmd) error
	opened          map[string]bool
	// The JSON-RPC reader publishes only for the current document.
	mu        sync.Mutex
	pending   string
	expected  int
	firstOpen bool
	updates   chan []diagnostic
}

func connect(cmd *exec.Cmd, root, workspace string, codec jsonrpc2.ObjectCodec) (*client, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	stream := jsonrpc2.NewBufferedStream(pipes{out, in}, codec)
	tree, err := proctree.Start(cmd)
	if err != nil {
		stream.Close()
		return nil, err
	}
	c := &client{cmd: cmd, tree: tree, root: root, workspace: workspace}
	handler := jsonrpc2.HandlerWithError(c.handle).SuppressErrClosed()
	c.conn = jsonrpc2.NewConn(context.Background(), stream, handler, jsonrpc2.SetLogger(log.New(io.Discard, "", 0)))
	return c, nil
}

func start(ctx context.Context, cmd *exec.Cmd, root, workspace, server string, killTree func(*exec.Cmd) error) (*client, error) {
	c, err := connect(cmd, root, workspace, jsonrpc2.VSCodeObjectCodec{})
	if err != nil {
		return nil, err
	}
	c.killTree = killTree
	abort := context.AfterFunc(ctx, c.kill)
	err = c.initialize(ctx, server)
	if !abort() || err != nil {
		c.kill()
		c.close()
		if err == nil {
			err = ctx.Err()
		}
		return nil, err
	}
	return c, nil
}

func (c *client) initialize(ctx context.Context, server string) error {
	opts := object{}
	switch server {
	case "gopls":
		opts["pullDiagnostics"] = true
	case "vscode-html-language-server":
		opts["embeddedLanguages"] = object{"css": true, "javascript": true}
	}
	var result struct {
		Capabilities *struct {
			DiagnosticProvider any
			PositionEncoding   string
		}
	}
	err := c.conn.Call(ctx, "initialize", object{
		"processId": os.Getpid(), "rootUri": fileURI(c.root),
		"workspaceFolders": c.folders(), "initializationOptions": opts,
		"capabilities": object{
			"workspace":    object{"workspaceFolders": true, "configuration": true},
			"textDocument": object{"diagnostic": object{}, "publishDiagnostics": object{"versionSupport": true}},
		},
	}, &result)
	if err != nil {
		return err
	}
	if result.Capabilities == nil {
		return errors.New("missing LSP server capabilities")
	}
	if enc := result.Capabilities.PositionEncoding; enc != "" && enc != "utf-16" {
		return fmt.Errorf("不支持位置编码 %s", enc)
	}
	c.pull = result.Capabilities.DiagnosticProvider != nil && result.Capabilities.DiagnosticProvider != false
	return c.conn.Notify(ctx, "initialized", object{})
}

func (c *client) folders() []object {
	return []object{{"uri": fileURI(c.root), "name": filepath.Base(c.root)}}
}

func (c *client) handle(_ context.Context, _ *jsonrpc2.Conn, r *jsonrpc2.Request) (any, error) {
	switch r.Method {
	case "workspace/configuration":
		var cfg struct{ Items []struct{ Section string } }
		if r.Params != nil {
			_ = json.Unmarshal(*r.Params, &cfg)
		}
		settings := make([]any, len(cfg.Items))
		for i, item := range cfg.Items {
			switch item.Section {
			case "css", "scss", "less":
				settings[i] = object{"validate": true}
			case "html":
				settings[i] = object{"validate": object{"styles": true, "scripts": true}}
			}
		}
		return settings, nil
	case "workspace/workspaceFolders":
		return c.folders(), nil
	case "workspace/applyEdit":
		return object{"applied": false}, nil
	case "window/workDoneProgress/create", "client/registerCapability", "client/unregisterCapability", "workspace/diagnostic/refresh":
		return nil, nil
	case "textDocument/publishDiagnostics":
		var p publication
		if r.Params == nil || json.Unmarshal(*r.Params, &p) != nil || p.Diagnostics == nil {
			return nil, nil
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		// After the first snapshot a delayed unversioned publication
		// cannot be distinguished from a reply for the current edit.
		if c.updates != nil && samePath(uriPath(p.URI), c.pending) &&
			((p.Version == nil && c.firstOpen) || (p.Version != nil && *p.Version == c.expected)) {
			select {
			case <-c.updates:
			default:
			}
			c.updates <- p.Diagnostics
		}
		return nil, nil
	}
	if r.Notif {
		return nil, nil
	}
	return nil, &jsonrpc2.Error{Code: jsonrpc2.CodeMethodNotFound, Message: "unsupported client method"}
}

func (c *client) disconnected() bool {
	select {
	case <-c.conn.DisconnectNotify():
		return true
	default:
		return false
	}
}

func (c *client) kill() {
	c.killOnce.Do(func() {
		if c.killTree != nil {
			_ = c.killTree(c.cmd)
		}
		if err := c.tree.Kill(); err != nil {
			_ = c.cmd.Process.Kill()
		}
	})
}

// Keep the job alive across launcher exit, then disarm or join any late
// timeout callback before releasing its handle.
func (c *client) wait() error {
	err := c.cmd.Wait()
	c.killOnce.Do(func() {})
	c.tree.Close()
	return err
}

func (c *client) close() {
	grace := time.Second
	if c.dataDir != "" {
		grace = 5 * time.Second
	} // Eclipse flushes indexes on shutdown.
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	timer := time.AfterFunc(grace, c.kill)
	if !c.disconnected() {
		if c.conn.Call(ctx, "shutdown", nil, nil) == nil {
			_ = c.conn.Notify(ctx, "exit", nil)
		}
	}
	_ = c.conn.Close()
	_ = c.wait()
	if c.release != nil {
		c.release()
	}
	timer.Stop()
	if c.dataDir != "" {
		removeTempDir(c.dataDir)
	}
}

// syncDocument starts one document version. Keep its push subscription alive
// until the caller finishes reading diagnostics for this snapshot.
func (c *client) syncDocument(ctx context.Context, lang, path, text string, diagnostics bool) error {
	var err error
	uri := fileURI(path)
	if c.uri != "" && c.uri != uri {
		if err := c.conn.Notify(ctx, "textDocument/didClose", object{"textDocument": object{"uri": c.uri}}); err != nil {
			return err
		}
		c.uri = ""
	}
	c.version++
	if c.opened == nil {
		c.opened = make(map[string]bool)
	}
	key := uri
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	if diagnostics && !c.pull {
		c.mu.Lock()
		c.firstOpen = !c.opened[key]
		c.pending, c.expected, c.updates = path, c.version, make(chan []diagnostic, 1)
		c.mu.Unlock()
	}
	c.opened[key] = true
	if c.uri == "" {
		err = c.conn.Notify(ctx, "textDocument/didOpen", object{"textDocument": object{
			"uri": uri, "languageId": lang, "version": c.version, "text": text,
		}})
	} else {
		err = c.conn.Notify(ctx, "textDocument/didChange", object{
			"textDocument": object{"uri": uri, "version": c.version}, "contentChanges": []object{{"text": text}},
		})
	}
	if err != nil {
		return err
	}
	c.uri = uri
	return nil
}

func (c *client) stopUpdates() {
	c.mu.Lock()
	c.updates = nil
	c.mu.Unlock()
}

func (c *client) query(ctx context.Context, lang, path, text string, pos position, op string) ([]Item, error) {
	if op == "diagnostics" && !c.pull {
		defer c.stopUpdates()
	}
	if err := c.syncDocument(ctx, lang, path, text, op == "diagnostics"); err != nil {
		return nil, err
	}
	doc := object{"uri": c.uri}
	if op == "diagnostics" {
		return c.diagnostics(ctx, path, doc)
	}
	params := object{"textDocument": doc, "position": pos}
	method := "textDocument/definition"
	if op == "refs" {
		method = "textDocument/references"
		params["context"] = object{"includeDeclaration": false}
	}
	var raw json.RawMessage
	if err := c.call(ctx, method, params, &raw); err != nil {
		return nil, err
	}
	return locations(c.workspace, raw)
}

func (c *client) call(ctx context.Context, method string, params object, result any) error {
	id := jsonrpc2.ID{Str: fmt.Sprintf("query-%d", c.version), IsString: true}
	w, err := c.conn.DispatchCall(ctx, method, params, jsonrpc2.PickID(id))
	if err != nil {
		return err
	}
	if err = w.Wait(ctx, result); err != nil && ctx.Err() != nil {
		_ = c.conn.Notify(context.Background(), "$/cancelRequest", object{"id": id})
	}
	return err
}

func locations(root string, raw json.RawMessage) ([]Item, error) {
	var locs []location
	if len(raw) > 0 && raw[0] == '{' {
		locs = make([]location, 1)
		if err := json.Unmarshal(raw, &locs[0]); err != nil {
			return nil, err
		}
	} else if err := json.Unmarshal(raw, &locs); err != nil {
		return nil, err
	}
	var items []Item
	for _, loc := range locs {
		if loc.TargetURI != "" {
			loc.URI, loc.Range = loc.TargetURI, loc.TargetSelectionRange
		}
		path := uriPath(loc.URI)
		if path == "" {
			continue
		}
		items = append(items, item(root, path, loc.Range.Start))
	}
	return items, nil
}

func item(root, path string, pos position) Item {
	if rel, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(rel) {
		path = rel
	}
	return Item{Path: filepath.ToSlash(path), Line: pos.Line + 1, Column: pos.Character + 1}
}

func (c *client) diagnostics(ctx context.Context, path string, doc object) ([]Item, error) {
	var ds []diagnostic
	if c.pull {
		var result struct{ Items []diagnostic }
		if err := c.call(ctx, "textDocument/diagnostic", object{"textDocument": doc}, &result); err != nil {
			return nil, err
		}
		if result.Items == nil {
			return nil, ErrPending
		}
		ds = result.Items
	} else {
		// Push servers may publish syntax errors first and type errors later.
		waitForFirst := 5 * time.Second
		if c.dataDir != "" || strings.EqualFold(filepath.Ext(path), ".cs") {
			waitForFirst = 30 * time.Second
		}
		timer := time.NewTimer(waitForFirst)
		defer timer.Stop()
		received := false
	wait:
		for {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-c.conn.DisconnectNotify():
				return nil, jsonrpc2.ErrClosed
			case ds = <-c.updates:
				received = true
				timer.Reset(250 * time.Millisecond)
			case <-timer.C:
				if !received {
					return nil, ErrPending
				}
				break wait
			}
		}
	}
	items := make([]Item, 0, len(ds))
	for _, d := range ds {
		it := item(c.workspace, path, d.Range.Start)
		it.Severity, it.Message = d.Severity, strings.TrimSpace(d.Message)
		items = append(items, it)
	}
	return items, nil
}

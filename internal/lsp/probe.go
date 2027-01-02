package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/sourcegraph/jsonrpc2"
)

func serverLanguage(server string) (language, bool) {
	for _, lang := range languages {
		if lang.server == server {
			return lang, true
		}
	}
	return language{}, false
}

func KnownServer(server string) bool {
	_, ok := serverLanguage(server)
	return ok
}

// Probe runs one registered server without creating a project inventory.
func Probe(w io.Writer, server string, command Command, kill func(*exec.Cmd) error) int {
	ctx, cancel := context.WithTimeout(context.Background(), serverTimeout(server))
	defer cancel()
	return probe(ctx, w, server, command, kill)
}

func probe(ctx context.Context, w io.Writer, server string, command Command, kill func(*exec.Cmd) error) int {
	lang, ok := serverLanguage(server)
	if !ok {
		return 2
	}
	fail := func(status, hint string) int {
		fmt.Fprintf(w, "%s: %s — %s\n", server, status, hint)
		return 1
	}
	exe, err := Resolve(server)
	if err != nil {
		return fail("not-found", "check PATH or set "+executableKey(server)+" to an absolute executable path")
	}
	release, err := hold(server, exe)
	if err != nil {
		return fail("startup-failed", err.Error())
	}
	defer release()
	root, err := os.MkdirTemp("", "axoncode-lsp-probe-")
	if err != nil {
		return fail("startup-failed", "check temporary directory permissions")
	}
	defer removeTempDir(root)
	root, err = filepath.Abs(root)
	if err != nil {
		return fail("startup-failed", "check the temporary directory path")
	}
	exe, args, err := launchArgs(launchRelease(server, exe), exe, filepath.Join(root, ".data"), lang.args)
	if err != nil {
		return fail("missing-runtime", "check JAVA_HOME and JDK installation")
	}
	cmd := command(root, exe, args...)
	cmd.Dir = root
	cmd.Env = append(cmd.Environ(), "PWD="+root)
	var stderr probeStderr
	cmd.Stderr = &stderr
	cmd.WaitDelay = time.Second
	codec := new(probeCodec)
	c, err := connect(cmd, root, root, codec)
	if err != nil {
		return fail("startup-failed", "check executable permissions and sandbox settings")
	}

	// The deadline includes shutdown and waiting for the actual process exit.
	lifetime, terminate := context.WithCancel(ctx)
	defer terminate()
	c.killTree = kill
	done := make(chan struct{})
	stop := context.AfterFunc(lifetime, func() {
		defer close(done)
		c.kill()
	})
	err = c.initialize(ctx, server)
	if err == nil {
		var result json.RawMessage
		err = c.conn.Call(ctx, "shutdown", nil, &result)
		if err == nil && string(result) != "null" {
			err = errors.New("invalid shutdown response")
		}
	}
	if err == nil {
		err = c.conn.Notify(ctx, "exit", nil)
	}
	// A rejected response can leave a healthy process waiting for more input.
	// Preserve the protocol failure even if closing stdin makes it exit nonzero.
	var pipeErr *os.PathError
	protocolError := codec.invalid.Load() || (err != nil && ctx.Err() == nil &&
		!errors.Is(err, jsonrpc2.ErrClosed) && !errors.As(err, &pipeErr))
	_ = c.conn.Close()
	if protocolError {
		terminate()
	}
	waitErr := c.wait()
	if !stop() {
		<-done
	}
	if protocolError {
		return fail("protocol-error", "verify the server supports LSP over stdio and writes only protocol messages to stdout")
	}
	if ctx.Err() != nil {
		return fail("timeout", "check for a stalled server or toolchain and retry")
	}
	if err != nil || waitErr != nil {
		if hint := stderr.runtimeHint(server); hint != "" {
			return fail("missing-runtime", hint)
		}
		return fail("startup-failed", "check the server installation, runtime and sandbox permissions")
	}
	fmt.Fprintf(w, "%s: available — LSP handshake only, project build not checked\n", server)
	return 0
}

// jsonrpc2 reports a closed connection for both EOF and malformed input.
type probeCodec struct {
	jsonrpc2.VSCodeObjectCodec
	invalid atomic.Bool
}

func (c *probeCodec) ReadObject(r *bufio.Reader, v any) error {
	// An empty stream is a process failure. EOF after a partial frame is a
	// protocol failure, even when the server printed an unframed banner.
	if _, err := r.Peek(1); err != nil {
		return err
	}
	err := c.VSCodeObjectCodec.ReadObject(r, v)
	if err != nil && !errors.Is(err, os.ErrClosed) {
		c.invalid.Store(true)
	}
	return err
}

// Drain all stderr, retaining only a bounded prefix for classification.
// Never print child output, RPC errors or environment values.
type probeStderr []byte

func (s *probeStderr) Write(p []byte) (int, error) {
	*s = append(*s, p[:min(len(p), 8192-len(*s))]...)
	return len(p), nil
}

func (s probeStderr) runtimeHint(server string) string {
	msg := strings.ToLower(string(s))
	has := func(part string) bool { return strings.Contains(msg, part) }
	if server == "rust-analyzer" && has("rust-analyzer") && (has("not installed") || has("not available") || has("unknown binary") || has("does not have") || has("rustup component add")) {
		return "install the component for the active toolchain with rustup component add rust-analyzer"
	}
	if has("java_home") || has("java runtime") || has("java: not found") || has("unsupportedclassversionerror") {
		return "install a compatible JDK and check JAVA_HOME"
	}
	if has("you must install or update .net") || has("dotnet: not found") {
		return "install the required .NET runtime and check PATH"
	}
	if has("cannot find module") || has("node: not found") || has("‘node’") || has("'node' is not recognized") {
		return "check Node.js and reinstall the server package"
	}
	return ""
}

package workflow

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type countingStore struct {
	*memStore
	puts atomic.Int32
}

func (s *countingStore) Put(seq int, result string) {
	s.puts.Add(1)
	s.memStore.Put(seq, result)
}

func TestStructuredResume(t *testing.T) {
	const valid = `{"scores":[1,2]}`
	const prefix = `export default async function main() {
		const step = () => agent("review", {schema: {
			type:"object", required:["scores"], additionalProperties:false,
			properties:{scores:{type:"array",items:{$ref:"#/$defs/score"}}},
			$defs:{score:{type:"integer", minimum:0}}
		}});
	`
	for _, parallel := range []bool{false, true} {
		name, body := "serial", "return await step();"
		if parallel {
			name, body = "parallel", "return JSON.stringify(await parallel([step]));"
		}
		t.Run(name, func(t *testing.T) {
			script := &Script{Name: name, Source: prefix + body + "}"}
			store := &countingStore{memStore: newMemStore()}
			replies := []string{`{"scores":`, `{}`, `{"scores":["1"]}`, `{"scores":[-1]}`, valid + " {}", valid}
			var calls int
			opts := RunOptions{Results: store, Executor: ExecutorFunc(func(context.Context, AgentCall) (string, error) {
				calls++
				return replies[min(calls, len(replies))-1], nil
			})}
			for i := 0; i < len(replies)-1; i++ {
				got, err := Run(t.Context(), script, opts)
				if parallel && (err != nil || got != "[null]") || !parallel && err == nil {
					t.Fatalf("attempt %d = %q, %v", i, got, err)
				}
				if store.puts.Load() != 0 || calls != i+1 {
					t.Fatalf("attempt %d: puts=%d calls=%d", i, store.puts.Load(), calls)
				}
			}
			// 模拟旧版本写入的、语法正确但字段类型错误的记录。
			store.memStore.Put(0, `{"scores":false}`)
			want := valid
			if parallel {
				want = "[" + valid + "]"
			}
			for range 2 {
				got, err := Run(t.Context(), script, opts)
				if err != nil || got != want || calls != len(replies) || store.puts.Load() != 1 {
					t.Fatalf("resume = %q, %v, calls=%d puts=%d", got, err, calls, store.puts.Load())
				}
			}
			if cached, ok := store.Get(0); !ok || cached != valid {
				t.Fatalf("cached = %q, %v", cached, ok)
			}
		})
	}
}

func TestStructuredBatchKeepsTextAndValidSiblings(t *testing.T) {
	const raw = "  not JSON {\n"
	store := newMemStore()
	store.Put(0, `{"n":`)
	store.Put(2, `{"n":2}`)
	const step = `{"schema":{"type":"object","required":["n"]}}`
	var calls atomic.Int32
	opts := RunOptions{Results: store, Executor: ExecutorFunc(func(_ context.Context, call AgentCall) (string, error) {
		calls.Add(1)
		if !call.HasSchema() {
			return raw, nil
		}
		return `{"n":1}`, nil
	})}
	for range 2 {
		results := runBatch(t.Context(), 0, []string{step, `{"schema":null}`, step}, opts)
		for i, want := range []string{`{"n":1}`, raw, `{"n":2}`} {
			if !results[i].OK || results[i].Result != want {
				t.Fatalf("results = %+v", results)
			}
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestInvalidSchemaFailsBeforeExecution(t *testing.T) {
	store := newMemStore()
	store.Put(0, "{}")
	opts := RunOptions{Results: store, Executor: ExecutorFunc(func(context.Context, AgentCall) (string, error) {
		t.Fatal("invalid schema reached executor")
		return "", nil
	})}
	path := filepath.Join(t.TempDir(), "schema.json")
	if err := os.WriteFile(path, []byte(`{"type":"object"}`), 0600); err != nil {
		t.Fatal(err)
	}
	file := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(path), "/")}
	for _, payload := range []string{
		`{"schema":{"type":"wrong"}}`,
		fmt.Sprintf(`{"schema":{"$ref":%q}}`, file.String()),
		`{"schema":{"$ref":"https://example.invalid/schema"}}`,
	} {
		if _, err := runAgent(t.Context(), 0, payload, opts, nil); err == nil {
			t.Errorf("accepted %s", payload)
		}
	}
}

package agent

import (
	"testing"

	"axoncode/workflow"
)

func TestExtractJSONBlock_BalancedAmongProse(t *testing.T) {
	cases := []struct{ in, want string }{
		// 前后都有含 }/] 的解释文字 → 只取中间配平的对象
		{`解释一下:{"a":1,"b":[2,3]} 完毕}]`, `{"a":1,"b":[2,3]}`},
		// 字符串字面量内的括号不参与计数
		{`{"msg":"a} b]"}`, `{"msg":"a} b]"}`},
		// ```json 围栏
		{"```json\n{\"x\":1}\n```", `{"x":1}`},
		// 数组
		{`prefix [1,2,{"k":"v"}] suffix`, `[1,2,{"k":"v"}]`},
	}
	for _, c := range cases {
		if got := extractJSONBlock(c.in); got != c.want {
			t.Errorf("extractJSONBlock(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestWorkflowJournal_NestedScopes(t *testing.T) {
	workflowTestHome(t)
	workspace := t.TempDir()
	parent := &workflow.Script{Name: "parent", Source: "parent source"}
	child := &workflow.Script{Name: "child", Source: "child source"}
	j, _, _ := openWorkflowJournal(workspace, parent, "one")
	j.child(0, child, "x").Put(0, "from-first")

	j, _, _ = openWorkflowJournal(workspace, parent, "one")
	if got, ok := j.child(0, child, "x").Get(0); !ok || got != "from-first" {
		t.Fatalf("same nested call = %q, %v", got, ok)
	}
	otherArgs, _, _ := openWorkflowJournal(workspace, parent, "two")
	otherParent, _, _ := openWorkflowJournal(workspace, &workflow.Script{Name: "other", Source: parent.Source}, "one")
	for name, other := range map[string]*workflowJournal{
		"top level":    j,
		"second call":  j.child(1, child, "x"),
		"child args":   j.child(0, child, "y"),
		"child source": j.child(0, &workflow.Script{Name: child.Name, Source: "changed"}, "x"),
		"parent args":  otherArgs.child(0, child, "x"),
		"parent name":  otherParent.child(0, child, "x"),
	} {
		if got, ok := other.Get(0); ok {
			t.Errorf("%s unexpectedly reused %q", name, got)
		}
	}
	parent.Source += "// changed"
	changed, _, _ := openWorkflowJournal(workspace, parent, "one")
	if got, ok := changed.child(0, child, "x").Get(0); ok {
		t.Errorf("changed parent unexpectedly reused %q", got)
	}
}

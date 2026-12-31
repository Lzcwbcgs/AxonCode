package workflow

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// ResultValidator 为同一步的缓存、重试和最终结果编译同一份约束。
// 未声明 schema 的结果是普通文本，连空串也不应被修改或拒绝。
func (c AgentCall) ResultValidator() (func(string) error, error) {
	if !c.HasSchema() {
		return func(string) error { return nil }, nil
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(c.Schema))
	if err != nil {
		return nil, fmt.Errorf("workflow: 无效的 JSON Schema: %w", err)
	}
	const root = "urn:axoncode:workflow:output"
	compiler := jsonschema.NewCompiler()
	// 默认 loader 能读本地文件。只解析内嵌引用，不为脚本访问文件或网络。
	compiler.UseLoader(jsonschema.SchemeURLLoader{})
	if err := compiler.AddResource(root, doc); err != nil {
		return nil, fmt.Errorf("workflow: 注册 JSON Schema 失败: %w", err)
	}
	schema, err := compiler.Compile(root)
	if err != nil {
		return nil, fmt.Errorf("workflow: 无效的 JSON Schema: %w", err)
	}
	return func(result string) error {
		if !utf8.ValidString(result) {
			return fmt.Errorf("workflow: 结构化结果不是有效的 UTF-8")
		}
		value, err := jsonschema.UnmarshalJSON(strings.NewReader(result))
		if err != nil {
			return fmt.Errorf("workflow: 结构化结果不是完整的 JSON: %w", err)
		}
		if err := schema.Validate(value); err != nil {
			return fmt.Errorf("workflow: 结构化结果不符合 JSON Schema: %w", err)
		}
		return nil
	}, nil
}

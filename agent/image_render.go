package agent

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"axoncode/tools"
)

// imagePlaceholderRe 匹配消息文本里的 [Image #N] 占位符(N 对应 ChatMessage.ImagePaths 的第 N 张)。
var imagePlaceholderRe = regexp.MustCompile(`\[Image #(\d+)\]`)

// 带图消息尾部追加的提醒语 —— 显式告诉模型"该不该看图/该不该调 OCR",直接而可靠。
// 放在用户那条消息里(非 system/工具表),不影响前缀缓存;且对每条带图消息都确定性追加
// (不只加最后一条),历史渲染才稳定、缓存不 miss。
const (
	visionReminder    = "(注:你是视觉模型,无需调用 OCR 工具,请直接识别本条消息中的图片。)"
	nonVisionReminder = "(注:你不是视觉模型,看不到图片本身,请调用 OCR 工具按本条消息中给出的图片路径逐一识别;不要凭空猜测图片内容。)"
)

// renderConvoImages 把携带图片(ImagePaths 非空)的消息,按"当轮要跑的模型支不支持视觉"即时渲染成
// 发送形态;其余消息原样返回。返回的是副本,**不改动 convo 的规范形态**(规范形态只存路径不存
// base64 —— 历史小、缓存友好;base64 只在发请求这一刻临时生成)。
//
//   - vision=true  → 文本(去掉 [Image #N])+ 各图 base64 image_url,模型直接看图;
//   - vision=false → [Image #N] 替换成图片绝对路径放进文本,模型用 img_ocr 按路径识别。
//
// 入口路由和中途 SwitchModel 都走这里 —— 同一条带图消息,发给视觉模型是 base64、发给非视觉模型
// 是路径+OCR,所以模型中途从视觉切到非视觉也不会因带着 base64 被 4xx 拒掉。
func renderConvoImages(convo []ChatMessage, vision bool) ([]ChatMessage, error) {
	out := make([]ChatMessage, len(convo))
	for i, m := range convo {
		if len(m.ImagePaths) == 0 {
			if !vision && hasImageParts(m) {
				m = stripImageParts(m)
			}
			out[i] = m
			continue
		}
		rendered, err := renderImages(m, vision)
		out[i] = rendered
		// An expired historical attachment must not prevent future turns.
		if err != nil && i == len(convo)-1 {
			return out, err
		}
	}
	return out, nil
}

// hasImageParts 判断消息的 ContentParts 里有没有图片(image_url)part。
func hasImageParts(m ChatMessage) bool {
	for _, p := range m.ContentParts {
		if p.Type == "image_url" {
			return true
		}
	}
	return false
}

// stripImageParts 把消息里的图片 part 剥掉,只把文本拼回 Content(给非视觉模型用)。
func stripImageParts(m ChatMessage) ChatMessage {
	var b strings.Builder
	for _, p := range m.ContentParts {
		if p.Type == "text" && p.Text != "" {
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString(p.Text)
		}
	}
	// 只有图片、没有一句文字的消息(贴图不打字),剥完就成了空内容 ——
	// 空的 user 消息序列化出来没有 content 字段,服务端直接 400。
	// 用与 renderImageOCR 相同的提示兜底,顺带让模型知道这里本来有图。
	text := b.String()
	if strings.TrimSpace(text) == "" {
		text = nonVisionReminder
	}
	return ChatMessage{
		Role:             m.Role,
		Content:          text,
		ReasoningContent: m.ReasoningContent,
		ToolCalls:        m.ToolCalls,
		ToolCallID:       m.ToolCallID,
		Name:             m.Name,
	}
}

// Read each attachment at its first reference. Unreferenced images follow the text.
// Failed paths never appear in the model input, including after a vision downgrade.
func renderImages(m ChatMessage, vision bool) (ChatMessage, error) {
	var parts []ContentPart
	var text strings.Builder
	var firstErr error
	seen := make(map[string]bool)
	attached := false
	addText := func(seg string) {
		if !vision {
			text.WriteString(seg)
			return
		}
		if seg = strings.TrimSpace(seg); seg != "" {
			parts = append(parts, ContentPart{Type: "text", Text: seg})
		}
	}
	attach := func(idx int) {
		path := filepath.Clean(m.ImagePaths[idx])
		if seen[path] {
			return
		}
		seen[path] = true
		img, err := tools.ReadImage(path)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("图片 #%d: %w", idx+1, err)
			}
			addText("[图片不可用]")
			return
		}
		attached = true
		if !vision {
			addText(" " + img.Path + " ")
			return
		}
		url := "data:" + img.MIME + ";base64," + base64.StdEncoding.EncodeToString(img.Data)
		parts = append(parts, ContentPart{Type: "image_url", ImageURL: &ImageURL{URL: url}})
	}
	prev := 0
	for _, loc := range imagePlaceholderRe.FindAllStringSubmatchIndex(m.Content, -1) {
		addText(m.Content[prev:loc[0]])
		prev = loc[1]
		idx, _ := strconv.Atoi(m.Content[loc[2]:loc[3]])
		if idx >= 1 && idx <= len(m.ImagePaths) {
			attach(idx - 1)
		}
	}
	addText(m.Content[prev:])
	for i := range m.ImagePaths {
		attach(i)
	}
	if !attached {
		return ChatMessage{Role: m.Role, Content: strings.TrimSpace(m.Content + " [图片不可用]")}, firstErr
	}
	if !vision {
		return ChatMessage{Role: m.Role, Content: strings.TrimSpace(text.String()) + "\n\n" + nonVisionReminder}, firstErr
	}
	addText(visionReminder)
	return ChatMessage{Role: m.Role, ContentParts: parts}, firstErr
}

// ocrTargetsInlinedImage 判断(对视觉模型而言)这次 OCR 调用是不是在"绕路 OCR 它本可直接看的图"。
// 命中两类即拦截:
//
//	(a) 路径精确等于本轮已内联给它的某张图(ImagePaths);
//	(b) 路径落在 axoncode 自己的粘贴缓存目录 ~/.axoncode/ocr/cache 内 —— 那里的文件对视觉模型一律是
//	    "已内联看过"的图;视觉轮里模型甚至会**瞎猜一个(可能不存在的)缓存路径**来 OCR((a) 抓不到),
//	    用目录前缀把这种猜测也一并拦下。
//
// 解析失败 / 路径既不在 ImagePaths 也不在缓存目录 → false 放行(视觉模型 OCR 一个外部文件是正当需求)。
func ocrTargetsInlinedImage(argsJSON string, convo []ChatMessage) bool {
	var args struct {
		Path string `json:"path"`
	}
	if json.Unmarshal([]byte(argsJSON), &args) != nil {
		return false
	}
	target := filepath.Clean(strings.TrimSpace(args.Path))
	if target == "" {
		return false
	}
	// (a) 精确命中本轮已内联的某张图
	for _, m := range convo {
		for _, p := range m.ImagePaths {
			if filepath.Clean(p) == target {
				return true
			}
		}
	}
	// (b) 落在粘贴缓存目录内(含模型瞎猜的、甚至不存在的缓存路径)
	if dir := tools.PasteCacheDir(); dir != "" {
		if target == dir || strings.HasPrefix(target, dir+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// priorOCRResult 在历史里查这个图片路径是否「已经 OCR 过」:命中则返回上次结果文本 + true。
//
// 用途:用户在提示词里给了图片路径(纯文本,赖在历史里删不掉),模型每轮看到路径就反复调 OCR,
// 用户说"别识别了"也拦不住(issue #146)。据此短路:第二次起不再真跑 OCR,直接回上次结果。
//
// 关联方式:OCR 的目标路径在 assistant 消息的 tool_calls[].arguments 里,而结果在对应的 tool 消息正文里,
// 两者靠 tool_call_id 配对。先建 id→path 映射(只收 OCR 调用),再找该路径对应的 OCR 结果消息。
func priorOCRResult(argsJSON string, convo []ChatMessage) (string, bool) {
	var args struct {
		Path string `json:"path"`
	}
	if json.Unmarshal([]byte(argsJSON), &args) != nil {
		return "", false
	}
	target := filepath.Clean(strings.TrimSpace(args.Path))
	if target == "" {
		return "", false
	}
	ocrCallPath := map[string]string{} // tool_call_id → OCR 目标路径
	for _, m := range convo {
		for _, tc := range m.ToolCalls {
			if tc.Function.Name != "OCR" {
				continue
			}
			var a struct {
				Path string `json:"path"`
			}
			if json.Unmarshal([]byte(tc.Function.Arguments), &a) != nil {
				continue
			}
			if p := filepath.Clean(strings.TrimSpace(a.Path)); p != "" {
				ocrCallPath[tc.ID] = p
			}
		}
	}
	for _, m := range convo {
		if m.Role == "tool" && ocrCallPath[m.ToolCallID] == target {
			return m.Content, true
		}
	}
	return "", false
}

func ocrImageFilePath(argsJSON string) (string, error) {
	var args struct {
		Path string `json:"path"`
	}
	if json.Unmarshal([]byte(argsJSON), &args) != nil || strings.TrimSpace(args.Path) == "" {
		return "", fmt.Errorf("OCR 参数解析失败: 缺少有效图片路径")
	}
	img, err := tools.ReadImage(strings.TrimSpace(args.Path))
	if err != nil {
		return "", err
	}
	return img.Path, nil
}

// isImageInputUnsupported 判断错误是否是"该端点/模型不接受图片输入"(发了 base64 才会撞)。
// 命中则上层把该模型降级为无视觉、改走 OCR 重发。匹配宽松些以兼容各家措辞。
//   - MiMo: HTTP 404 "No endpoints found that support image input"
//   - 其它常见: "does not support image", "image input is not supported" 等
func isImageInputUnsupported(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	if strings.Contains(s, "image input") {
		return true
	}
	return strings.Contains(s, "image") &&
		(strings.Contains(s, "not support") || strings.Contains(s, "no endpoints") || strings.Contains(s, "unsupported"))
}

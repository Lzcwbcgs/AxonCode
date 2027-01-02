package agent

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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

type imageFiles []os.FileInfo

func (files imageFiles) contains(info os.FileInfo) bool {
	return slices.ContainsFunc(files, func(other os.FileInfo) bool { return os.SameFile(other, info) })
}

// A turn reuses successful decode checks, but only the last request's
// attachments and pending injections count as already visible to the model.
type imageTurn struct {
	validator tools.ImageValidator
	visible   imageFiles
	// Keep validated OCR observations only for this turn, never in persisted history.
	ocr map[string]*tools.ImageSnapshot
}

// renderConvoImages 把携带图片(ImagePaths 非空)的消息,按"当轮要跑的模型支不支持视觉"即时渲染成
// 发送形态;其余消息原样返回。返回的是副本,**不改动 convo 的规范形态**(规范形态只存路径不存
// base64 —— 历史小、缓存友好;base64 只在发请求这一刻临时生成)。
//
//   - vision=true  → 文本(去掉 [Image #N])+ 各图 base64 image_url,模型直接看图;
//   - vision=false → [Image #N] 替换成图片绝对路径放进文本,模型用 img_ocr 按路径识别。
//
// 每轮按所选模型的视觉能力渲染图片，非视觉模型使用路径和 OCR。
func (turn *imageTurn) renderConvoImages(convo []ChatMessage, vision bool) ([]ChatMessage, error) {
	turn.visible = nil
	current := -1
	for i := len(convo) - 1; i >= 0; i-- {
		if convo[i].Role == "user" {
			current = i
			break
		}
	}
	// Release snapshots dropped by context compaction.
	retained := make(map[string]*tools.ImageSnapshot)
	out := make([]ChatMessage, len(convo))
	for i, m := range convo {
		if len(m.ImagePaths) == 0 {
			if !vision && hasImageParts(m) {
				m = stripImageParts(m)
			}
			out[i] = m
			continue
		}
		rendered, err := turn.renderImages(m, vision)
		out[i] = rendered
		// Only a fresh user attachment can block a request. OCR is a tool observation.
		if err != nil && i == current && m.OCRImageHash == "" {
			return out, err
		}
		if m.OCRImageHash != "" {
			path := m.ImagePaths[0]
			if img := turn.ocr[path]; img != nil {
				retained[path] = img
			}
		}
	}
	turn.ocr = retained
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
func (turn *imageTurn) renderImages(m ChatMessage, vision bool) (ChatMessage, error) {
	var parts []ContentPart
	var text strings.Builder
	var firstErr error
	seen := make(map[string]bool)
	var attached imageFiles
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
		img, err := turn.attachment(path, m.OCRImageHash, vision)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("图片 #%d: %w", idx+1, err)
			}
			addText("[图片不可用]")
			return
		}
		if attached.contains(img.Info) {
			return
		}
		attached = append(attached, img.Info)
		if !vision {
			addText(" " + img.Path + " ")
			return
		}
		turn.visible = append(turn.visible, img.Info)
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
		} else if !vision {
			addText(m.Content[loc[0]:loc[1]])
		}
	}
	addText(m.Content[prev:])
	for i := range m.ImagePaths {
		attach(i)
	}
	if len(attached) == 0 {
		if m.OCRImageHash != "" {
			return ChatMessage{Role: m.Role, Content: "[此前 OCR 请求的图片已不可用]"}, firstErr
		}
		return ChatMessage{Role: m.Role, Content: strings.TrimSpace(m.Content + " [图片不可用]")}, firstErr
	}
	if !vision {
		return ChatMessage{Role: m.Role, Content: strings.TrimSpace(text.String()) + "\n\n" + nonVisionReminder}, firstErr
	}
	addText(visionReminder)
	return ChatMessage{Role: m.Role, ContentParts: parts}, firstErr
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

// Reserve a file immediately so aliases in the same tool batch cannot inject
// it twice. On the next request the visible set is rebuilt from actual inputs.
func (turn *imageTurn) reserveOCRImage(argsJSON string) (string, error) {
	var args struct {
		Path string `json:"path"`
	}
	if json.Unmarshal([]byte(argsJSON), &args) != nil || strings.TrimSpace(args.Path) == "" {
		return "", fmt.Errorf("OCR 参数解析失败: 缺少有效图片路径")
	}
	path := strings.TrimSpace(args.Path)
	// Vision models sometimes guess nonexistent paths in the paste cache.
	if tools.InPasteCache(path) {
		return "", nil
	}
	img, err := turn.validator.ReadImage(path)
	if err != nil {
		return "", err
	}
	if turn.visible.contains(img.Info) {
		return "", nil
	}
	if !turn.canRetain(img) {
		return "", fmt.Errorf("本轮 OCR 图片缓存已达上限，请在下一轮继续读取")
	}
	turn.visible = append(turn.visible, img.Info)
	if turn.ocr == nil {
		turn.ocr = make(map[string]*tools.ImageSnapshot)
	}
	turn.ocr[img.Path] = img
	return img.Path, nil
}

// Do not evict images awaiting injection: the source may already have been removed.
const ocrSnapshotBytes = 32 << 20

func (turn *imageTurn) canRetain(img *tools.ImageSnapshot) bool {
	remaining := ocrSnapshotBytes - cap(img.Data)
	count := 1
	for path, prior := range turn.ocr {
		if path != img.Path {
			remaining -= cap(prior.Data)
			count++
		}
	}
	return count <= 128 && remaining >= 0
}

func (turn *imageTurn) ocrMessage(path string) ChatMessage {
	img := turn.ocr[path]
	return ChatMessage{
		Role:         "user",
		Content:      "[Image #1]（上一步请求 OCR 的图片。）",
		ImagePaths:   []string{path},
		OCRImageHash: hex.EncodeToString(img.SHA256[:]),
	}
}

func (turn *imageTurn) attachment(path, hash string, vision bool) (*tools.ImageSnapshot, error) {
	// Only vision requests can consume the snapshot. OCR needs a live, authorized path.
	if vision && hash != "" {
		if img := turn.ocr[path]; img != nil && hex.EncodeToString(img.SHA256[:]) == hash {
			return img, nil
		}
	}
	img, err := turn.validator.ReadImage(path)
	if err == nil && hash != "" && hex.EncodeToString(img.SHA256[:]) != hash {
		return nil, fmt.Errorf("OCR 图片内容已变更")
	}
	return img, err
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

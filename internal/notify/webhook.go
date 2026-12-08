// Package notify 提供同步完成变更摘要、熔断报警、异常失败及上游低余额预警的多渠道富媒体推送工具。
// 自动识别以下渠道并渲染对应的高颜值原生格式：
//   - 飞书（Feishu/Lark）：原生交互式彩色卡片（msg_type: interactive），支持状态主题色、双列指标、分割线与页脚；
//   - 钉钉（DingTalk）：结构化 Markdown 消息（msgtype: markdown）；
//   - 企业微信（WeCom）：彩色高亮 Markdown 消息（msgtype: markdown）；
//   - Server酱（Turbo / Server酱³）：结构化 Markdown 表格与分段正文（title + desp），支持完整 URL 或直接填 SendKey；
//   - 通用 Webhook：标准结构化 JSON 报文。
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Level 定义通知级别，用于自动匹配卡片顶部颜色与状态图标。
type Level string

const (
	LevelInfo    Level = "info"    // 普通/测试信息（蓝色）
	LevelSuccess Level = "success" // 同步成功（绿色）
	LevelWarning Level = "warning" // 警告/低余额/价格波动（橙色）
	LevelError   Level = "error"   // 熔断/同步失败（红色）
)

// Field 表示通知卡片中的单个键值对指标项。
type Field struct {
	Label string `json:"label"` // 指标名称（例如「活跃分组 / 模型」）
	Value string `json:"value"` // 指标取值（例如「16 组 · 380 模型」）
}

// Message 定义跨渠道统一的结构化通知消息模型。
type Message struct {
	Level    Level    `json:"level"`    // 通知级别：info | success | warning | error
	Title    string   `json:"title"`    // 主标题（不含图标，渲染器自动按 Level 补齐状态图标）
	Subtitle string   `json:"subtitle"` // 副标题或单行核心摘要
	Fields   []Field  `json:"fields"`   // 核心关键指标列表（飞书以双列网格排版，Server酱以表格排版）
	Details  []string `json:"details"`  // 变更明细、异常原因或告警条目列表
	Footer   string   `json:"footer"`   // 页脚说明（留空默认展示服务名与当前北京时间）
}

// serverChan3KeyPattern 匹配 Server酱³ 的 SendKey 格式（例如 sctp1234tXXXX），提取数字 UID。
var serverChan3KeyPattern = regexp.MustCompile(`^sctp(\d+)t[A-Za-z0-9_-]+$`)

// serverChanTurboKeyPattern 匹配 Server酱 Turbo 的 SendKey 格式（例如 SCT123456TXXXX）。
var serverChanTurboKeyPattern = regexp.MustCompile(`^SCT[A-Za-z0-9_-]+$`)

// NormalizeWebhookURL 规范化推送地址；若用户直接填写了 Server酱 SendKey，则自动补全官方推送 URL。
func NormalizeWebhookURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return trimmed
	}
	if m := serverChan3KeyPattern.FindStringSubmatch(trimmed); len(m) == 2 {
		return fmt.Sprintf("https://%s.push.ft07.com/send/%s.send", m[1], trimmed)
	}
	if serverChanTurboKeyPattern.MatchString(trimmed) {
		return fmt.Sprintf("https://sctapi.ftqq.com/%s.send", trimmed)
	}
	return trimmed
}

// DetectChannelName 根据 Webhook 地址返回友好的渠道中文名称，便于测试通知与日志展示。
func DetectChannelName(webhookURL string) string {
	lower := strings.ToLower(NormalizeWebhookURL(webhookURL))
	switch {
	case isServerChanURL(lower):
		if strings.Contains(lower, "push.ft07.com") {
			return "Server酱³"
		}
		return "Server酱 Turbo"
	case isFeishuURL(lower):
		return "飞书机器人卡片"
	case strings.Contains(lower, "dingtalk.com"):
		return "钉钉机器人 Markdown"
	case strings.Contains(lower, "qyapi.weixin.qq.com"):
		return "企业微信机器人 Markdown"
	default:
		return "通用 JSON Webhook"
	}
}

// isServerChanURL 判断目标地址是否属于 Server酱推送端点。
func isServerChanURL(lowerURL string) bool {
	return strings.Contains(lowerURL, "sctapi.ftqq.com") ||
		strings.Contains(lowerURL, "push.ft07.com") ||
		strings.Contains(lowerURL, "sc.ftqq.com")
}

// isFeishuURL 判断目标地址是否属于飞书 / Lark 群机器人端点。
func isFeishuURL(lowerURL string) bool {
	return strings.Contains(lowerURL, "feishu.cn") || strings.Contains(lowerURL, "larksuite.com")
}

// levelMeta 返回通知级别对应的图标、飞书卡片头色模板与企微字体颜色。
func levelMeta(lv Level) (icon, feishuTemplate, wecomColor string) {
	switch lv {
	case LevelSuccess:
		return "✅", "green", "info"
	case LevelWarning:
		return "⚠️", "orange", "warning"
	case LevelError:
		return "🚨", "red", "warning"
	default:
		return "🔔", "blue", "info"
	}
}

// defaultFooterText 生成带当前时间的统一页脚文案。
func defaultFooterText(custom string) string {
	ts := time.Now().Format("2006-01-02 15:04:05")
	if strings.TrimSpace(custom) != "" {
		return fmt.Sprintf("%s · %s", strings.TrimSpace(custom), ts)
	}
	return fmt.Sprintf("NewAPI-Sync-Hub 自动同步中心 · %s", ts)
}

// buildFeishuCardPayload 构造飞书原生交互式富媒体卡片报文（msg_type: interactive）。
func buildFeishuCardPayload(msg Message) map[string]any {
	icon, headerTemplate, _ := levelMeta(msg.Level)
	headerTitle := strings.TrimSpace(msg.Title)
	if !strings.HasPrefix(headerTitle, icon) {
		headerTitle = icon + " " + headerTitle
	}

	elements := make([]any, 0, 6)

	// 1. 副标题 / 核心摘要说明区
	if strings.TrimSpace(msg.Subtitle) != "" {
		elements = append(elements, map[string]any{
			"tag":     "markdown",
			"content": msg.Subtitle,
		})
	}

	// 2. 双列结构化指标区（每项 is_short=true 自动两列并排对齐）
	if len(msg.Fields) > 0 {
		fields := make([]any, 0, len(msg.Fields))
		for _, f := range msg.Fields {
			fields = append(fields, map[string]any{
				"is_short": true,
				"text": map[string]any{
					"tag":     "lark_md",
					"content": fmt.Sprintf("**%s**\n%s", f.Label, f.Value),
				},
			})
		}
		elements = append(elements, map[string]any{
			"tag":    "div",
			"fields": fields,
		})
	}

	// 3. 分割线与详细变更 / 告警条目区
	if len(msg.Details) > 0 {
		elements = append(elements, map[string]any{"tag": "hr"})
		var sb strings.Builder
		for i, d := range msg.Details {
			if i > 0 {
				sb.WriteString("\n")
			}
			line := strings.TrimSpace(d)
			if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "• ") {
				sb.WriteString(line)
			} else {
				sb.WriteString("• ")
				sb.WriteString(line)
			}
		}
		elements = append(elements, map[string]any{
			"tag":     "markdown",
			"content": sb.String(),
		})
	}

	// 4. 灰色底部时间戳页脚
	elements = append(elements, map[string]any{"tag": "hr"})
	elements = append(elements, map[string]any{
		"tag": "note",
		"elements": []any{
			map[string]any{
				"tag":     "plain_text",
				"content": defaultFooterText(msg.Footer),
			},
		},
	})

	return map[string]any{
		"msg_type": "interactive",
		"card": map[string]any{
			"config": map[string]any{
				"wide_screen_mode": true,
				"enable_forward":   true,
			},
			"header": map[string]any{
				"template": headerTemplate,
				"title": map[string]any{
					"tag":     "plain_text",
					"content": headerTitle,
				},
			},
			"elements": elements,
		},
	}
}

// buildServerChanMarkdown 构造面向 Server酱（微信/App 渲染）的高可读 Markdown 表格与分段正文。
func buildServerChanMarkdown(msg Message) string {
	var sb strings.Builder
	if strings.TrimSpace(msg.Subtitle) != "" {
		sb.WriteString("> ")
		sb.WriteString(strings.ReplaceAll(strings.TrimSpace(msg.Subtitle), "\n", "\n> "))
		sb.WriteString("\n\n")
	}
	if len(msg.Fields) > 0 {
		sb.WriteString("| 指标项 | 当前详情 |\n| :--- | :--- |\n")
		for _, f := range msg.Fields {
			val := strings.ReplaceAll(strings.TrimSpace(f.Value), "\n", " ")
			val = strings.ReplaceAll(val, "|", "\\|")
			sb.WriteString(fmt.Sprintf("| **%s** | %s |\n", f.Label, val))
		}
		sb.WriteString("\n")
	}
	if len(msg.Details) > 0 {
		sb.WriteString("### 详细说明\n\n")
		for _, d := range msg.Details {
			line := strings.TrimSpace(d)
			if strings.HasPrefix(line, "- ") {
				sb.WriteString(line)
			} else {
				sb.WriteString("- " + line)
			}
			sb.WriteString("\n\n")
		}
	}
	sb.WriteString("---\n\n")
	sb.WriteString("*" + defaultFooterText(msg.Footer) + "*")
	return sb.String()
}

// buildDingTalkMarkdown 构造钉钉群机器人 Markdown 文本。
func buildDingTalkMarkdown(msg Message) string {
	icon, _, _ := levelMeta(msg.Level)
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("### %s %s\n\n", icon, strings.TrimSpace(msg.Title)))
	if strings.TrimSpace(msg.Subtitle) != "" {
		sb.WriteString(fmt.Sprintf("> %s\n\n", strings.TrimSpace(msg.Subtitle)))
	}
	for _, f := range msg.Fields {
		sb.WriteString(fmt.Sprintf("- **%s**：%s\n", f.Label, f.Value))
	}
	if len(msg.Details) > 0 {
		sb.WriteString("\n---\n")
		for _, d := range msg.Details {
			sb.WriteString(fmt.Sprintf("- %s\n", strings.TrimSpace(d)))
		}
	}
	sb.WriteString(fmt.Sprintf("\n> %s", defaultFooterText(msg.Footer)))
	return sb.String()
}

// buildWeComMarkdown 构造企业微信机器人彩色 Markdown 文本。
func buildWeComMarkdown(msg Message) string {
	icon, _, color := levelMeta(msg.Level)
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("## %s <font color=\"%s\">%s</font>\n", icon, color, strings.TrimSpace(msg.Title)))
	if strings.TrimSpace(msg.Subtitle) != "" {
		sb.WriteString(fmt.Sprintf("> %s\n\n", strings.TrimSpace(msg.Subtitle)))
	}
	for _, f := range msg.Fields {
		sb.WriteString(fmt.Sprintf("> **%s**：%s\n", f.Label, f.Value))
	}
	if len(msg.Details) > 0 {
		sb.WriteString("\n")
		for _, d := range msg.Details {
			sb.WriteString(fmt.Sprintf("- %s\n", strings.TrimSpace(d)))
		}
	}
	sb.WriteString(fmt.Sprintf("\n<font color=\"comment\">%s</font>", defaultFooterText(msg.Footer)))
	return sb.String()
}

// buildPlainText 构造适用于通用 Webhook 的纯文本汇总。
func buildPlainText(msg Message) string {
	icon, _, _ := levelMeta(msg.Level)
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("%s %s\n", icon, strings.TrimSpace(msg.Title)))
	if strings.TrimSpace(msg.Subtitle) != "" {
		sb.WriteString(strings.TrimSpace(msg.Subtitle) + "\n")
	}
	for _, f := range msg.Fields {
		sb.WriteString(fmt.Sprintf("- %s: %s\n", f.Label, f.Value))
	}
	for _, d := range msg.Details {
		sb.WriteString("• " + strings.TrimSpace(d) + "\n")
	}
	sb.WriteString(defaultFooterText(msg.Footer))
	return sb.String()
}

// SendMessage 按结构化 Message 模型向配置的 Webhook 地址发送各渠道美化后的富媒体通知。
func SendMessage(ctx context.Context, webhookURL string, msg Message) error {
	targetURL := NormalizeWebhookURL(webhookURL)
	if targetURL == "" {
		return nil
	}
	if msg.Level == "" {
		msg.Level = LevelInfo
	}

	lower := strings.ToLower(targetURL)
	serverChan := isServerChanURL(lower)
	feishu := isFeishuURL(lower)
	dingtalk := strings.Contains(lower, "dingtalk.com")
	wecom := strings.Contains(lower, "qyapi.weixin.qq.com")

	var payload any
	switch {
	case feishu:
		payload = buildFeishuCardPayload(msg)
	case serverChan:
		icon, _, _ := levelMeta(msg.Level)
		scTitle := strings.TrimSpace(msg.Title)
		if !strings.HasPrefix(scTitle, icon) {
			scTitle = icon + " " + scTitle
		}
		payload = map[string]any{
			"title": scTitle,
			"desp":  buildServerChanMarkdown(msg),
		}
	case dingtalk:
		payload = map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]string{
				"title": msg.Title,
				"text":  buildDingTalkMarkdown(msg),
			},
		}
	case wecom:
		payload = map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]string{
				"content": buildWeComMarkdown(msg),
			},
		}
	default:
		plain := buildPlainText(msg)
		payload = map[string]any{
			"level":     msg.Level,
			"title":     msg.Title,
			"subtitle":  msg.Subtitle,
			"fields":    msg.Fields,
			"details":   msg.Details,
			"message":   plain,
			"text":      plain,
			"timestamp": time.Now().Format(time.RFC3339),
		}
	}

	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 400 {
		return fmt.Errorf("Webhook 响应异常状态码: %d (%s)", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}

	// 校验主流国内平台 JSON 业务返回码（HTTP 200 时仍可能返回业务错误码）
	if len(bodyBytes) > 0 && (serverChan || feishu || dingtalk || wecom) {
		var bizResp struct {
			Code       int    `json:"code"`
			StatusCode int    `json:"StatusCode"`
			ErrCode    int    `json:"errcode"`
			Message    string `json:"message"`
			Msg        string `json:"msg"`
			ErrMsg     string `json:"errmsg"`
			Info       string `json:"info"`
		}
		if err := json.Unmarshal(bodyBytes, &bizResp); err == nil {
			code := bizResp.Code
			if code == 0 {
				code = bizResp.StatusCode
			}
			if code == 0 {
				code = bizResp.ErrCode
			}
			if code != 0 {
				errText := firstNonEmpty(bizResp.Message, bizResp.Msg, bizResp.ErrMsg, bizResp.Info, string(bodyBytes))
				return fmt.Errorf("%s推送失败 (code=%d): %s", DetectChannelName(targetURL), code, errText)
			}
		}
	}
	return nil
}

// SendWebhook 兼容旧版简单标题+正文调用签名，内部自动转换为结构化 Message 发送。
func SendWebhook(ctx context.Context, webhookURL, title, content string) error {
	lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(content), "\r\n", "\n"), "\n")
	details := make([]string, 0, len(lines))
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			details = append(details, strings.TrimSpace(l))
		}
	}
	return SendMessage(ctx, webhookURL, Message{
		Level:   LevelInfo,
		Title:   title,
		Details: details,
	})
}

// firstNonEmpty 返回首个去除空白后非空的字符串。
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

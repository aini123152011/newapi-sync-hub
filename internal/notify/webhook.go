// Package notify 提供同步完成变更摘要、熔断报警及上游低余额预警的 Webhook 消息推送工具。
// 自动识别 Server酱（Turbo / Server酱³，支持完整 URL 或直接填 SendKey）、飞书（Feishu/Lark）、
// 钉钉（DingTalk）、企业微信（WeCom）及通用 JSON Webhook 格式。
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
	// 已包含协议头则原样返回
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return trimmed
	}
	// 自动识别 Server酱³ SendKey（sctp{uid}t...）
	if m := serverChan3KeyPattern.FindStringSubmatch(trimmed); len(m) == 2 {
		return fmt.Sprintf("https://%s.push.ft07.com/send/%s.send", m[1], trimmed)
	}
	// 自动识别 Server酱 Turbo SendKey（SCT...）
	if serverChanTurboKeyPattern.MatchString(trimmed) {
		return fmt.Sprintf("https://sctapi.ftqq.com/%s.send", trimmed)
	}
	return trimmed
}

// isServerChanURL 判断目标地址是否属于 Server酱（Turbo / Server酱³ / 旧版）推送端点。
func isServerChanURL(lowerURL string) bool {
	return strings.Contains(lowerURL, "sctapi.ftqq.com") ||
		strings.Contains(lowerURL, "push.ft07.com") ||
		strings.Contains(lowerURL, "sc.ftqq.com")
}

// formatMarkdownParagraphs 将普通单换行转换为双换行，确保在 Server酱微信 Markdown 渲染中分段清晰。
func formatMarkdownParagraphs(content string) string {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	return strings.Join(lines, "\n\n")
}

// SendWebhook 向配置的 Webhook 地址推送标题与正文通知。
func SendWebhook(ctx context.Context, webhookURL, title, content string) error {
	targetURL := NormalizeWebhookURL(webhookURL)
	if targetURL == "" {
		return nil
	}
	fullText := fmt.Sprintf("【%s】\n%s", title, content)

	// 根据目标 URL 特征自动适配主流推送渠道的报文结构
	var payload any
	lower := strings.ToLower(targetURL)
	serverChan := isServerChanURL(lower)

	switch {
	case serverChan:
		// Server酱（Turbo 与 Server酱³）统一使用 title + desp(Markdown) 字段
		payload = map[string]any{
			"title": title,
			"desp":  formatMarkdownParagraphs(content),
		}
	case strings.Contains(lower, "feishu.cn") || strings.Contains(lower, "larksuite.com"):
		payload = map[string]any{
			"msg_type": "text",
			"content":  map[string]string{"text": fullText},
		}
	case strings.Contains(lower, "dingtalk.com") || strings.Contains(lower, "qyapi.weixin.qq.com"):
		payload = map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": fullText},
		}
	default:
		payload = map[string]any{
			"title":     title,
			"message":   content,
			"text":      fullText,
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

	// 校验 Server酱业务返回码（HTTP 200 时也可能因 SendKey 无效或超出每日额度返回 code != 0）
	if serverChan && len(bodyBytes) > 0 {
		var scResp struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Info    string `json:"info"`
		}
		if err := json.Unmarshal(bodyBytes, &scResp); err == nil && scResp.Code != 0 {
			msg := strings.TrimSpace(scResp.Message)
			if msg == "" {
				msg = strings.TrimSpace(scResp.Info)
			}
			return fmt.Errorf("Server酱推送失败 (code=%d): %s", scResp.Code, msg)
		}
	}
	return nil
}

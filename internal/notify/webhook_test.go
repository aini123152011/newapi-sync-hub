// Package notify 单元测试：验证飞书富媒体卡片、Server酱 Markdown 表格、钉钉/企微 Markdown 及业务错误码处理。
package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestNormalizeWebhookURL 验证 Server酱 SendKey 自动补全与标准 URL 透传行为。
func TestNormalizeWebhookURL(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "Server酱Turbo_SendKey自动补全",
			in:   "SCT123456Tabcdef",
			want: "https://sctapi.ftqq.com/SCT123456Tabcdef.send",
		},
		{
			name: "Server酱3_SendKey自动补全",
			in:   "sctp8899tAbCdEf123",
			want: "https://8899.push.ft07.com/send/sctp8899tAbCdEf123.send",
		},
		{
			name: "完整URL保持原样",
			in:   "https://sctapi.ftqq.com/SCT123456Tabcdef.send",
			want: "https://sctapi.ftqq.com/SCT123456Tabcdef.send",
		},
		{
			name: "空字符串返回空",
			in:   "   ",
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizeWebhookURL(tc.in)
			if got != tc.want {
				t.Fatalf("NormalizeWebhookURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestSendMessageFeishuInteractiveCard 验证飞书端点生成 interactive 富媒体彩色卡片并校验业务错误码。
func TestSendMessageFeishuInteractiveCard(t *testing.T) {
	var received map[string]any
	respCode := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		_ = json.NewDecoder(r.Body).Decode(&received)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": respCode,
			"msg":  "invalid hook",
		})
	}))
	defer srv.Close()

	feishuURL := srv.URL + "/open.feishu.cn/open-apis/bot/v2/hook/test"
	msg := Message{
		Level:    LevelSuccess,
		Title:    "NewAPI-Sync-Hub 同步完成",
		Subtitle: "定时同步已完成全部 7 阶段对齐",
		Fields: []Field{
			{Label: "📦 分组 / 模型", Value: "16 组 · 380 模型"},
			{Label: "💰 上游余额", Value: "$12.50"},
		},
		Details: []string{"新增渠道：生图"},
	}

	if err := SendMessage(context.Background(), feishuURL, msg); err != nil {
		t.Fatalf("飞书卡片推送失败: %v", err)
	}
	if received["msg_type"] != "interactive" {
		t.Fatalf("期望 msg_type=interactive，实际: %#v", received["msg_type"])
	}
	card, _ := received["card"].(map[string]any)
	header, _ := card["header"].(map[string]any)
	if header["template"] != "green" {
		t.Fatalf("期望绿色卡片头 template=green，实际: %#v", header["template"])
	}

	// 验证飞书业务非零错误码会返回 error
	respCode = 19024
	if err := SendMessage(context.Background(), feishuURL, msg); err == nil {
		t.Fatalf("预期飞书返回 code=19024 时报错，实际返回 nil")
	}
}

// TestSendMessageServerChanMarkdownTable 验证 Server酱发送结构化 Markdown 表格与业务错误码校验。
func TestSendMessageServerChanMarkdownTable(t *testing.T) {
	var received map[string]any
	returnCode := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		_ = json.NewDecoder(r.Body).Decode(&received)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    returnCode,
			"message": "quota exceeded",
		})
	}))
	defer srv.Close()

	scURL := srv.URL + "/sctapi.ftqq.com/SCTtest.send"
	err := SendMessage(context.Background(), scURL, Message{
		Level:    LevelWarning,
		Title:    "NewAPI-Sync-Hub 余额预警",
		Subtitle: "上游余额低于设定阈值",
		Fields: []Field{
			{Label: "当前余额", Value: "$3.20"},
			{Label: "预警线", Value: "$5.00"},
		},
		Details: []string{"请尽快为上游账号充值"},
	})
	if err != nil {
		t.Fatalf("预期 Server酱推送成功，实际报错: %v", err)
	}
	desp, _ := received["desp"].(string)
	if !strings.Contains(desp, "| **当前余额** | $3.20 |") {
		t.Fatalf("Server酱 desp 缺少 Markdown 表格: %q", desp)
	}

	returnCode = 40001
	if err := SendWebhook(context.Background(), scURL, "测试失败", "内容"); err == nil {
		t.Fatalf("预期业务错误码触发报错，但返回 nil")
	}
}

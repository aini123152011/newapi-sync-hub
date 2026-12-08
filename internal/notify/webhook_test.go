// Package notify 单元测试：验证 Server酱（Turbo/Server酱³）URL 规范化、报文格式与错误码处理。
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

// TestSendWebhookServerChanPayload 验证 Server酱路径下发送 title+desp 字段及业务错误码校验。
func TestSendWebhookServerChanPayload(t *testing.T) {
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

	// 在路径中携带特征字符串以触发 Server酱分支（不访问公网）
	scURL := srv.URL + "/sctapi.ftqq.com/SCTtest.send"
	if err := SendWebhook(context.Background(), scURL, "同步完成", "第一行\n第二行"); err != nil {
		t.Fatalf("预期推送成功，实际报错: %v", err)
	}
	if received["title"] != "同步完成" {
		t.Fatalf("title 不匹配: %#v", received["title"])
	}
	desp, _ := received["desp"].(string)
	if !strings.Contains(desp, "第一行\n\n第二行") {
		t.Fatalf("desp Markdown 分段不匹配: %q", desp)
	}

	// 验证 Server酱返回非零业务码时正确返回错误
	returnCode = 40001
	if err := SendWebhook(context.Background(), scURL, "测试失败", "内容"); err == nil {
		t.Fatalf("预期业务错误码触发报错，但返回 nil")
	}
}

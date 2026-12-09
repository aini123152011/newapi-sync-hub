// Package newapi 单元测试：验证进程级会话复用、401 自动无感续期（/api/user/auth/refresh）与停机自动注销。
package newapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// TestSessionReuseRefreshAndLogout 验证多次跨 Client 实例鉴权仅触发 1 次登录，过期优先刷新，停机正确注销。
func TestSessionReuseRefreshAndLogout(t *testing.T) {
	var loginCount int32
	var refreshCount int32
	var logoutCount int32
	var forceExpired atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/user/login":
			atomic.AddInt32(&loginCount, 1)
			http.SetCookie(w, &http.Cookie{Name: "refresh_token", Value: "rf-1", Path: "/"})
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"access_token": "tok-v1",
					"user":         map[string]any{"id": 1, "username": "admin", "quota": 5000000},
				},
			})
		case "/api/user/self":
			auth := r.Header.Get("Authorization")
			if forceExpired.Load() && auth == "Bearer tok-v1" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": "expired"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"id": 1, "username": "admin", "quota": 5000000},
			})
		case "/api/user/auth/refresh":
			atomic.AddInt32(&refreshCount, 1)
			if r.Header.Get("Origin") == "" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"access_token": "tok-v2"},
			})
		case "/api/user/auth/logout":
			atomic.AddInt32(&logoutCount, 1)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cfg := ClientConfig{BaseURL: srv.URL, Username: "admin", Password: "secret"}
	ctx := context.Background()

	// 1. 连续新建 5 个独立 Client 调用 EnsureAuth，应只发生 1 次真正登录
	for i := 0; i < 5; i++ {
		cli := NewClient(cfg)
		prof, err := cli.EnsureAuth(ctx)
		if err != nil {
			t.Fatalf("第 %d 次 EnsureAuth 失败: %v", i+1, err)
		}
		if prof.ID != 1 {
			t.Fatalf("期望 userID=1，实际 %d", prof.ID)
		}
	}
	if got := atomic.LoadInt32(&loginCount); got != 1 {
		t.Fatalf("期望只登录 1 次，实际登录 %d 次", got)
	}

	// 2. 模拟 tok-v1 过期，EnsureAuth 应走 /api/user/auth/refresh 无感续期且不新增登录
	forceExpired.Store(true)
	cli2 := NewClient(cfg)
	if _, err := cli2.EnsureAuth(ctx); err != nil {
		t.Fatalf("JWT 过期后自动刷新失败: %v", err)
	}
	if got := atomic.LoadInt32(&refreshCount); got != 1 {
		t.Fatalf("期望刷新 1 次，实际刷新 %d 次", got)
	}
	if got := atomic.LoadInt32(&loginCount); got != 1 {
		t.Fatalf("刷新成功后不应重复登录，实际登录 %d 次", got)
	}

	// 3. 优雅停机应注销已缓存的会话
	LogoutAllCachedSessions(ctx)
	if got := atomic.LoadInt32(&logoutCount); got != 1 {
		t.Fatalf("期望停机注销 1 次，实际注销 %d 次", got)
	}
}

// TestIsTransientNetErr 验证对容器重启窗口典型网络错误的准确识别。
func TestIsTransientNetErr(t *testing.T) {
	if !isTransientNetErr(context.DeadlineExceeded) {
		// 超时不应误判为短断连
	} else {
		t.Fatalf("DeadlineExceeded 不应判定为可立即重试的短断连")
	}
	if !isTransientNetErr(errStub("dial tcp 172.18.0.4:3000: connect: connection refused")) {
		t.Fatalf("connection refused 应判定为可重试短暂异常")
	}
	if !isTransientNetErr(errStub("read tcp: connection reset by peer")) {
		t.Fatalf("connection reset by peer 应判定为可重试短暂异常")
	}
}

type errStub string

func (e errStub) Error() string { return string(e) }

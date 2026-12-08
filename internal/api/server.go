// Package api 实现 NewAPI-Sync-Hub 的 HTTP 控制面路由、JWT 身份认证、REST 处理器（含 SSH 隧道与模型健康性能同步接口）、SSE 日志推送与内嵌前端 SPA 托管。
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"newapi-sync-hub/internal/crypto"
	"newapi-sync-hub/internal/engine"
	"newapi-sync-hub/internal/localpg"
	"newapi-sync-hub/internal/model"
	"newapi-sync-hub/internal/newapi"
	"newapi-sync-hub/internal/notify"
	"newapi-sync-hub/internal/scheduler"
	"newapi-sync-hub/internal/sse"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ServerConfig HTTP 服务初始化依赖配置。
type ServerConfig struct {
	AdminUser  string
	AdminPass  string
	DB         *gorm.DB
	Box        *crypto.Box
	Broker     *sse.Broker
	Reconciler *engine.Reconciler
	Scheduler  *scheduler.Manager
	FrontendFS fs.FS
}

// Server HTTP 服务实例（含上游余额 60 秒轻量内存缓存，避免频繁请求上游登录接口）。
type Server struct {
	cfg            ServerConfig
	balMu          sync.Mutex
	cachedBalUSD   float64
	cachedUpUser   string
	cachedBalUntil time.Time
}

// NewServer 创建 HTTP API 服务并完成全部路由与静态文件托管注册。
func NewServer(cfg ServerConfig) (*Server, *gin.Engine) {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())

	s := &Server{cfg: cfg}

	v1 := r.Group("/api/v1")
	{
		v1.GET("/health", s.handleHealth)
		v1.POST("/auth/login", s.handleLogin)

		auth := v1.Group("")
		auth.Use(s.jwtAuthMiddleware())
		{
			auth.GET("/dashboard", s.handleDashboard)
			auth.GET("/settings", s.handleGetSettings)
			auth.PUT("/settings", s.handleUpdateSettings)
			auth.POST("/settings/test", s.handleTestConnections)
			auth.POST("/settings/test-webhook", s.handleTestWebhook)
			auth.PUT("/scheduler", s.handleUpdateScheduler)

			auth.GET("/groups", s.handleGetGroups)
			auth.PUT("/groups/batch", s.handleBatchUpdateGroups)
			auth.GET("/models", s.handleGetModels)
			auth.GET("/local/channels", s.handleGetLocalChannels)

			auth.POST("/sync/preview", s.handleSyncPreview)
			auth.POST("/sync/execute", s.handleSyncExecute)
			auth.POST("/sync/perf", s.handleSyncPerfOnly)
			auth.GET("/sync/stream", s.handleSSEStream)

			auth.GET("/runs", s.handleListRuns)
			auth.GET("/runs/:id", s.handleGetRunDetail)
			auth.GET("/snapshots", s.handleListSnapshots)
			auth.POST("/snapshots/:id/rollback", s.handleRollbackSnapshot)
		}
	}

	s.registerSPA(r)
	return s, r
}

// handleHealth 容器健康检查接口。
func (s *Server) handleHealth(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"service": "newapi-sync-hub",
		"running": s.cfg.Reconciler.IsRunning(),
		"time":    time.Now().Format(time.RFC3339),
	})
}

// handleLogin 验证控制台管理员账号密码并签发有效期 7 天的 JWT 令牌。
func (s *Server) handleLogin(c *gin.Context) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	if strings.TrimSpace(req.Username) != s.cfg.AdminUser || req.Password != s.cfg.AdminPass {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "管理员用户名或密码错误"})
		return
	}

	claims := jwt.MapClaims{
		"sub": s.cfg.AdminUser,
		"iat": time.Now().Unix(),
		"exp": time.Now().Add(7 * 24 * time.Hour).Unix(),
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString(s.cfg.Box.KeyBytes())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "签发登录令牌失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"token":    signed,
			"username": s.cfg.AdminUser,
		},
	})
}

// jwtAuthMiddleware 校验 Authorization Bearer 请求头或 SSE URL 查询参数中的 JWT 令牌。
func (s *Server) jwtAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		raw := ""
		authHdr := c.GetHeader("Authorization")
		if strings.HasPrefix(authHdr, "Bearer ") {
			raw = strings.TrimSpace(strings.TrimPrefix(authHdr, "Bearer "))
		}
		if raw == "" {
			raw = strings.TrimSpace(c.Query("token"))
		}
		if raw == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "message": "未登录或令牌缺失"})
			return
		}
		parsed, err := jwt.Parse(raw, func(t *jwt.Token) (any, error) {
			if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
				return nil, errors.New("不支持的签名算法")
			}
			return s.cfg.Box.KeyBytes(), nil
		})
		if err != nil || !parsed.Valid {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "message": "登录会话已过期，请重新登录"})
			return
		}
		c.Next()
	}
}

// handleDashboard 返回总览监控台所需的核心统计指标、定时状态与最近同步历史。
func (s *Server) handleDashboard(c *gin.Context) {
	var settings model.SystemSettings
	s.cfg.DB.First(&settings, 1)
	var conn model.Connections
	s.cfg.DB.First(&conn, 1)

	var activeGroupsCount int64
	s.cfg.DB.Model(&model.GroupPolicy{}).Where("enabled = ? AND last_model_count > 0", true).Count(&activeGroupsCount)

	var totalGroupsCount int64
	s.cfg.DB.Model(&model.GroupPolicy{}).Count(&totalGroupsCount)

	var bindingCount int64
	s.cfg.DB.Model(&model.ResourceBinding{}).Count(&bindingCount)

	var recentRuns []model.SyncRun
	s.cfg.DB.Select("id, trigger_source, status, added_up_tokens, reused_up_tokens, deleted_up_tokens, created_channels, updated_channels, deleted_local_channels, deleted_local_tokens, synced_groups, synced_models, synced_perf_buckets, upstream_balance_usd, error_message, snapshot_id, duration_ms, created_at").
		Order("id DESC").Limit(8).Find(&recentRuns)

	latestBalance := 0.0
	if len(recentRuns) > 0 {
		latestBalance = recentRuns[0].UpstreamBalanceUSD
	}
	upUsername := conn.UpUsername

	// 使用 60 秒内存缓存读取上游实时余额，避免每次打开仪表盘都发起跨洋登录请求
	s.balMu.Lock()
	cacheValid := time.Now().Before(s.cachedBalUntil) && s.cachedUpUser != ""
	if cacheValid {
		latestBalance = s.cachedBalUSD
		upUsername = s.cachedUpUser
	}
	s.balMu.Unlock()

	if !cacheValid && conn.UpBaseURL != "" && (conn.UpPasswordEnc != "" || conn.UpAccessTokenEnc != "") {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 6*time.Second)
		upPass, _ := s.cfg.Box.Decrypt(conn.UpPasswordEnc)
		upPAT, _ := s.cfg.Box.Decrypt(conn.UpAccessTokenEnc)
		cli := newapi.NewClient(newapi.ClientConfig{
			BaseURL: conn.UpBaseURL, Username: conn.UpUsername, Password: upPass, PATToken: upPAT, UserID: conn.UpUserID, Timeout: 6 * time.Second,
		})
		if prof, err := cli.EnsureAuth(ctx); err == nil {
			latestBalance = prof.BalanceUSD
			upUsername = prof.Username
			s.balMu.Lock()
			s.cachedBalUSD = prof.BalanceUSD
			s.cachedUpUser = prof.Username
			s.cachedBalUntil = time.Now().Add(60 * time.Second)
			s.balMu.Unlock()
		}
		cancel()
	}

	localAuthConfigured := conn.LocalAdminPassEnc != "" || conn.LocalPATTokenEnc != ""
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"is_running":              s.cfg.Reconciler.IsRunning(),
			"scheduler":               s.cfg.Scheduler.GetStatus(),
			"global_group_multiplier": settings.GlobalGroupMultiplier,
			"sync_perf_metrics":       settings.SyncPerfMetrics,
			"ssh_enabled":             conn.SSHEnabled,
			"upstream_url":            conn.UpBaseURL,
			"upstream_user":           upUsername,
			"upstream_balance_usd":    latestBalance,
			"upstream_balance_warn":   settings.UpstreamBalanceWarnUSD,
			"local_url":               conn.LocalBaseURL,
			"local_auth_configured":   localAuthConfigured,
			"active_groups_count":     activeGroupsCount,
			"discovered_groups_count": totalGroupsCount,
			"managed_channels_count":  bindingCount,
			"recent_runs":             recentRuns,
		},
	})
}

// handleGetSettings 返回系统全局配置（含性能同步策略）与脱敏后的上下游及 SSH 隧道连接状态。
func (s *Server) handleGetSettings(c *gin.Context) {
	var settings model.SystemSettings
	s.cfg.DB.First(&settings, 1)
	var conn model.Connections
	s.cfg.DB.First(&conn, 1)

	sshPort := conn.SSHPort
	if sshPort <= 0 {
		sshPort = 22
	}
	sshUser := conn.SSHUser
	if sshUser == "" {
		sshUser = "root"
	}
	sshAuthType := conn.SSHAuthType
	if sshAuthType == "" {
		sshAuthType = "password"
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"settings":  settings,
			"scheduler": s.cfg.Scheduler.GetStatus(),
			"connections": gin.H{
				"up_base_url":          conn.UpBaseURL,
				"up_username":          conn.UpUsername,
				"has_up_password":      conn.UpPasswordEnc != "",
				"has_up_pat":           conn.UpAccessTokenEnc != "",
				"up_user_id":           conn.UpUserID,
				"local_base_url":       conn.LocalBaseURL,
				"local_admin_user":     conn.LocalAdminUser,
				"has_local_admin_pass": conn.LocalAdminPassEnc != "",
				"has_local_pat":        conn.LocalPATTokenEnc != "",
				"local_user_id":        conn.LocalUserID,
				"has_local_pg_dsn":     conn.LocalPGDSNEnc != "",
				"ssh_enabled":          conn.SSHEnabled,
				"ssh_host":             conn.SSHHost,
				"ssh_port":             sshPort,
				"ssh_user":             sshUser,
				"ssh_auth_type":        sshAuthType,
				"has_ssh_password":     conn.SSHPasswordEnc != "",
				"has_ssh_private_key":  conn.SSHPrivateKeyEnc != "",
			},
		},
	})
}

// handleUpdateSettings 保存系统全局策略、性能同步参数、上下游凭据与跨服务器 SSH 隧道配置。
func (s *Server) handleUpdateSettings(c *gin.Context) {
	var req struct {
		Settings struct {
			GlobalGroupMultiplier   float64 `json:"global_group_multiplier"`
			GlobalModelMultiplier   float64 `json:"global_model_multiplier"`
			ChannelNameTemplate     string  `json:"channel_name_template"`
			PurgeUpstreamOldTokens  bool    `json:"purge_upstream_old_tokens"`
			PurgeLocalOldChannels   bool    `json:"purge_local_old_channels"`
			PurgeLocalInvalidTokens bool    `json:"purge_local_invalid_tokens"`
			ProtectedChannelIDsJSON string  `json:"protected_channel_ids_json"`
			SyncPerfMetrics         bool    `json:"sync_perf_metrics"`
			PerfSyncMode            string  `json:"perf_sync_mode"`
			PerfSyncHours           int     `json:"perf_sync_hours"`
			PerfRTTOffsetMs         int     `json:"perf_rtt_offset_ms"`
			MinModelsCircuitBreaker int     `json:"min_models_circuit_breaker"`
			MaxPriceSpikeRatio      float64 `json:"max_price_spike_ratio"`
			UpstreamBalanceWarnUSD  float64 `json:"upstream_balance_warn_usd"`
			WebhookURL              string  `json:"webhook_url"`
		} `json:"settings"`
		Connections struct {
			UpBaseURL      string `json:"up_base_url"`
			UpUsername     string `json:"up_username"`
			UpPassword     string `json:"up_password"`
			UpPATToken     string `json:"up_pat_token"`
			ClearUpPAT     bool   `json:"clear_up_pat"`
			LocalBaseURL   string `json:"local_base_url"`
			LocalAdminUser string `json:"local_admin_user"`
			LocalAdminPass string `json:"local_admin_pass"`
			LocalPATToken  string `json:"local_pat_token"`
			ClearLocalPAT  bool   `json:"clear_local_pat"`
			LocalUserID    int    `json:"local_user_id"`
			LocalPGDSN     string `json:"local_pg_dsn"`
			SSHEnabled     bool   `json:"ssh_enabled"`
			SSHHost        string `json:"ssh_host"`
			SSHPort        int    `json:"ssh_port"`
			SSHUser        string `json:"ssh_user"`
			SSHAuthType    string `json:"ssh_auth_type"`
			SSHPassword    string `json:"ssh_password"`
			SSHPrivateKey  string `json:"ssh_private_key"`
			SSHPassphrase  string `json:"ssh_passphrase"`
		} `json:"connections"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "配置参数解析失败: " + err.Error()})
		return
	}

	var settings model.SystemSettings
	s.cfg.DB.First(&settings, 1)
	if req.Settings.GlobalGroupMultiplier > 0 {
		settings.GlobalGroupMultiplier = req.Settings.GlobalGroupMultiplier
	}
	if req.Settings.GlobalModelMultiplier > 0 {
		settings.GlobalModelMultiplier = req.Settings.GlobalModelMultiplier
	}
	if strings.TrimSpace(req.Settings.ChannelNameTemplate) != "" {
		settings.ChannelNameTemplate = strings.TrimSpace(req.Settings.ChannelNameTemplate)
	}
	settings.PurgeUpstreamOldTokens = req.Settings.PurgeUpstreamOldTokens
	settings.PurgeLocalOldChannels = req.Settings.PurgeLocalOldChannels
	settings.PurgeLocalInvalidTokens = req.Settings.PurgeLocalInvalidTokens
	if req.Settings.ProtectedChannelIDsJSON != "" {
		settings.ProtectedChannelIDsJSON = req.Settings.ProtectedChannelIDsJSON
	} else {
		settings.ProtectedChannelIDsJSON = "[]"
	}
	settings.SyncPerfMetrics = req.Settings.SyncPerfMetrics
	if req.Settings.PerfSyncMode == "overwrite" {
		settings.PerfSyncMode = "overwrite"
	} else {
		settings.PerfSyncMode = "fill_empty"
	}
	if req.Settings.PerfSyncHours >= 1 && req.Settings.PerfSyncHours <= 168 {
		settings.PerfSyncHours = req.Settings.PerfSyncHours
	}
	if req.Settings.PerfRTTOffsetMs >= 0 {
		settings.PerfRTTOffsetMs = req.Settings.PerfRTTOffsetMs
	}
	if req.Settings.MinModelsCircuitBreaker >= 1 {
		settings.MinModelsCircuitBreaker = req.Settings.MinModelsCircuitBreaker
	}
	if req.Settings.MaxPriceSpikeRatio >= 1 {
		settings.MaxPriceSpikeRatio = req.Settings.MaxPriceSpikeRatio
	}
	settings.UpstreamBalanceWarnUSD = req.Settings.UpstreamBalanceWarnUSD
	settings.WebhookURL = strings.TrimSpace(req.Settings.WebhookURL)
	s.cfg.DB.Save(&settings)

	var conn model.Connections
	s.cfg.DB.First(&conn, 1)
	if strings.TrimSpace(req.Connections.UpBaseURL) != "" {
		conn.UpBaseURL = strings.TrimSpace(req.Connections.UpBaseURL)
	}
	conn.UpUsername = strings.TrimSpace(req.Connections.UpUsername)
	if req.Connections.UpPassword != "" {
		conn.UpPasswordEnc, _ = s.cfg.Box.Encrypt(req.Connections.UpPassword)
	}
	if req.Connections.ClearUpPAT {
		conn.UpAccessTokenEnc = ""
	} else if req.Connections.UpPATToken != "" {
		conn.UpAccessTokenEnc, _ = s.cfg.Box.Encrypt(req.Connections.UpPATToken)
	}

	if strings.TrimSpace(req.Connections.LocalBaseURL) != "" {
		conn.LocalBaseURL = strings.TrimSpace(req.Connections.LocalBaseURL)
	}
	conn.LocalAdminUser = strings.TrimSpace(req.Connections.LocalAdminUser)
	if req.Connections.LocalAdminPass != "" {
		conn.LocalAdminPassEnc, _ = s.cfg.Box.Encrypt(req.Connections.LocalAdminPass)
	}
	if req.Connections.ClearLocalPAT {
		conn.LocalPATTokenEnc = ""
	} else if req.Connections.LocalPATToken != "" {
		conn.LocalPATTokenEnc, _ = s.cfg.Box.Encrypt(req.Connections.LocalPATToken)
	}
	if req.Connections.LocalUserID > 0 {
		conn.LocalUserID = req.Connections.LocalUserID
	}
	if req.Connections.LocalPGDSN != "" {
		conn.LocalPGDSNEnc, _ = s.cfg.Box.Encrypt(req.Connections.LocalPGDSN)
	}

	// 保存跨服务器 SSH 隧道配置
	conn.SSHEnabled = req.Connections.SSHEnabled
	conn.SSHHost = strings.TrimSpace(req.Connections.SSHHost)
	if req.Connections.SSHPort > 0 {
		conn.SSHPort = req.Connections.SSHPort
	} else if conn.SSHPort <= 0 {
		conn.SSHPort = 22
	}
	if strings.TrimSpace(req.Connections.SSHUser) != "" {
		conn.SSHUser = strings.TrimSpace(req.Connections.SSHUser)
	}
	if req.Connections.SSHAuthType == "key" {
		conn.SSHAuthType = "key"
	} else {
		conn.SSHAuthType = "password"
	}
	if req.Connections.SSHPassword != "" {
		conn.SSHPasswordEnc, _ = s.cfg.Box.Encrypt(req.Connections.SSHPassword)
	}
	if req.Connections.SSHPrivateKey != "" {
		conn.SSHPrivateKeyEnc, _ = s.cfg.Box.Encrypt(req.Connections.SSHPrivateKey)
	}
	if req.Connections.SSHPassphrase != "" {
		conn.SSHPassphraseEnc, _ = s.cfg.Box.Encrypt(req.Connections.SSHPassphrase)
	}
	s.cfg.DB.Save(&conn)

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "系统配置已保存"})
}

// handleTestConnections 一键实测上游鉴权、目标站 New API 管理接口鉴权与目标站 PostgreSQL（直连或经由 SSH 隧道）连通性。
func (s *Server) handleTestConnections(c *gin.Context) {
	var conn model.Connections
	s.cfg.DB.First(&conn, 1)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 18*time.Second)
	defer cancel()

	upPass, _ := s.cfg.Box.Decrypt(conn.UpPasswordEnc)
	upPAT, _ := s.cfg.Box.Decrypt(conn.UpAccessTokenEnc)
	localPass, _ := s.cfg.Box.Decrypt(conn.LocalAdminPassEnc)
	localPAT, _ := s.cfg.Box.Decrypt(conn.LocalPATTokenEnc)
	pgDSN, _ := s.cfg.Box.Decrypt(conn.LocalPGDSNEnc)
	tunnel := s.cfg.Reconciler.BuildTunnelFromConn(conn)

	upRes := gin.H{"ok": false}
	upCli := newapi.NewClient(newapi.ClientConfig{
		BaseURL: conn.UpBaseURL, Username: conn.UpUsername, Password: upPass, PATToken: upPAT, UserID: conn.UpUserID,
	})
	if prof, err := upCli.EnsureAuth(ctx); err != nil {
		upRes["message"] = err.Error()
	} else {
		upRes["ok"] = true
		upRes["message"] = "连接与鉴权正常"
		upRes["username"] = prof.Username
		upRes["balance_usd"] = prof.BalanceUSD
	}

	localRes := gin.H{"ok": false}
	localCli := newapi.NewClient(newapi.ClientConfig{
		BaseURL: conn.LocalBaseURL, Username: conn.LocalAdminUser, Password: localPass, PATToken: localPAT, UserID: conn.LocalUserID,
	})
	if prof, err := localCli.EnsureAuth(ctx); err != nil {
		localRes["message"] = err.Error()
	} else if chs, cerr := localCli.ListAllChannels(ctx); cerr != nil {
		localRes["message"] = "已登录但读取管理接口失败: " + cerr.Error()
	} else {
		localRes["ok"] = true
		localRes["message"] = "管理员权限校验通过"
		localRes["username"] = prof.Username
		localRes["channel_count"] = len(chs)
	}

	pgRes := gin.H{"ok": false}
	if err := localpg.Ping(ctx, pgDSN, tunnel); err != nil {
		pgRes["message"] = err.Error()
	} else {
		pgRes["ok"] = true
		if tunnel.Enabled {
			pgRes["message"] = "PostgreSQL 连接正常 (经由内置 SSH 加密隧道)"
		} else {
			pgRes["message"] = "PostgreSQL 直连正常"
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"upstream":  upRes,
			"local_api": localRes,
			"local_pg":  pgRes,
		},
	})
}

// handleTestWebhook 发送一条结构化富媒体测试卡片到已保存或传入的 Webhook 地址。
func (s *Server) handleTestWebhook(c *gin.Context) {
	var req struct {
		WebhookURL string `json:"webhook_url"`
	}
	_ = c.ShouldBindJSON(&req)
	var settings model.SystemSettings
	s.cfg.DB.First(&settings, 1)

	urlStr := strings.TrimSpace(req.WebhookURL)
	if urlStr == "" {
		urlStr = settings.WebhookURL
	}
	if urlStr == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请先填写 Webhook 地址"})
		return
	}

	schedStatus := s.cfg.Scheduler.GetStatus()
	schedText := "已暂停"
	if schedStatus.Enabled {
		schedText = "运行中 (`" + schedStatus.CronExpr + "`)"
	}
	warnText := "未启用"
	if settings.UpstreamBalanceWarnUSD > 0 {
		warnText = "$" + strconv.FormatFloat(settings.UpstreamBalanceWarnUSD, 'f', 2, 64) + " USD"
	}

	testMsg := notify.Message{
		Level:    notify.LevelInfo,
		Title:    "NewAPI-Sync-Hub 推送连通性测试",
		Subtitle: "这是一条来自控制台的测试通知，说明当前推送通道已配置成功。",
		Fields: []notify.Field{
			{Label: "📡 识别渠道", Value: notify.DetectChannelName(urlStr)},
			{Label: "✅ 连通状态", Value: "校验通过"},
			{Label: "⏱️ 定时调度", Value: schedText},
			{Label: "💰 余额预警线", Value: warnText},
		},
		Details: []string{
			"后续当发生渠道/令牌增删、上游余额不足、价格异常波动、防误删熔断或同步失败时，将自动推送富媒体卡片通知。",
		},
	}

	if err := notify.SendMessage(c.Request.Context(), urlStr, testMsg); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "推送失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Webhook 测试消息发送成功"})
}

// handleUpdateScheduler 热更新定时任务启用状态与 Cron 表达式并持久化至数据库。
func (s *Server) handleUpdateScheduler(c *gin.Context) {
	var req struct {
		Enabled  bool   `json:"enabled"`
		CronExpr string `json:"cron_expr"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数错误"})
		return
	}
	req.CronExpr = strings.TrimSpace(req.CronExpr)
	if err := s.cfg.Scheduler.Apply(req.Enabled, req.CronExpr); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	s.cfg.DB.Model(&model.SystemSettings{}).Where("id = 1").Updates(map[string]any{
		"scheduler_enabled": req.Enabled,
		"cron_expr":         req.CronExpr,
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "定时调度策略已即时生效",
		"data":    s.cfg.Scheduler.GetStatus(),
	})
}

// handleGetGroups 拉取并返回上游分组与本地单分组加价策略的实时合并试算列表。
func (s *Server) handleGetGroups(c *gin.Context) {
	var settings model.SystemSettings
	s.cfg.DB.First(&settings, 1)

	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()

	items, _, prof, err := s.cfg.Reconciler.DiscoverUpstream(ctx)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"success": false, "message": err.Error()})
		return
	}
	bal := 0.0
	if prof != nil {
		bal = prof.BalanceUSD
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"global_group_multiplier": settings.GlobalGroupMultiplier,
			"upstream_balance_usd":    bal,
			"items":                   items,
		},
	})
}

// handleBatchUpdateGroups 批量保存全局默认加价系数与各分组独立加价规则、启用开关及路由排序。
func (s *Server) handleBatchUpdateGroups(c *gin.Context) {
	var req struct {
		GlobalGroupMultiplier *float64 `json:"global_group_multiplier"`
		Policies              []struct {
			GroupName          string  `json:"group_name"`
			Enabled            bool    `json:"enabled"`
			PricingMode        string  `json:"pricing_mode"`
			CustomMultiplier   float64 `json:"custom_multiplier"`
			FixedRatio         float64 `json:"fixed_ratio"`
			CustomDescription  string  `json:"custom_description"`
			InAutoGroups       bool    `json:"in_auto_groups"`
			AutoGroupPriority  int     `json:"auto_group_priority"`
			ModelBlacklistGlob string  `json:"model_blacklist_glob"`
			CustomBaseURL      string  `json:"custom_base_url"`
		} `json:"policies"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "参数格式错误: " + err.Error()})
		return
	}

	err := s.cfg.DB.Transaction(func(tx *gorm.DB) error {
		var settings model.SystemSettings
		if err := tx.First(&settings, 1).Error; err != nil {
			return err
		}
		if req.GlobalGroupMultiplier != nil && *req.GlobalGroupMultiplier > 0 {
			settings.GlobalGroupMultiplier = *req.GlobalGroupMultiplier
			if err := tx.Save(&settings).Error; err != nil {
				return err
			}
		}

		for _, p := range req.Policies {
			if strings.TrimSpace(p.GroupName) == "" {
				continue
			}
			var existing model.GroupPolicy
			_ = tx.Where("group_name = ?", p.GroupName).First(&existing).Error
			existing.GroupName = p.GroupName
			existing.Enabled = p.Enabled
			switch p.PricingMode {
			case "multiplier", "fixed", "inherit":
				existing.PricingMode = p.PricingMode
			default:
				existing.PricingMode = "inherit"
			}
			if p.CustomMultiplier > 0 {
				existing.CustomMultiplier = p.CustomMultiplier
			} else if existing.CustomMultiplier <= 0 {
				existing.CustomMultiplier = 1.0
			}
			if p.FixedRatio > 0 {
				existing.FixedRatio = p.FixedRatio
			} else if existing.FixedRatio <= 0 {
				existing.FixedRatio = 1.0
			}
			existing.CustomDescription = strings.TrimSpace(p.CustomDescription)
			existing.InAutoGroups = p.InAutoGroups
			existing.AutoGroupPriority = p.AutoGroupPriority
			existing.ModelBlacklistGlob = strings.TrimSpace(p.ModelBlacklistGlob)
			existing.CustomBaseURL = strings.TrimRight(strings.TrimSpace(p.CustomBaseURL), "/")
			existing.LastEffectiveRatio = engine.ComputeEffectiveRatio(existing.LastUpstreamRatio, settings.GlobalGroupMultiplier, existing)

			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "group_name"}},
				UpdateAll: true,
			}).Create(&existing).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "保存分组加价策略失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "分组加价策略已保存（点击「立即同步」即可推送至目标站）"})
}

// handleGetModels 并发拉取上游全量模型的四维定价清单与近 24 小时健康状态、延迟及吞吐 (TPS) 实时指标。
func (s *Server) handleGetModels(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()

	var (
		pricing     *newapi.PricingResponse
		perfSummary *newapi.PerfSummaryAllData
		discErr     error
		wg          sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, pricing, _, discErr = s.cfg.Reconciler.DiscoverUpstream(ctx)
	}()
	go func() {
		defer wg.Done()
		perfSummary, _ = s.cfg.Reconciler.FetchUpstreamPerfSummary(ctx, 24)
	}()
	wg.Wait()

	if discErr != nil {
		c.JSON(http.StatusBadGateway, gin.H{"success": false, "message": discErr.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"pricing_version": pricing.PricingVersion,
			"group_ratio":     pricing.GroupRatio,
			"usable_group":    pricing.UsableGroup,
			"models":          pricing.Data,
			"perf_summary":    perfSummary,
		},
	})
}

// handleGetLocalChannels 查询当前目标站 New API 中的渠道列表，供前端勾选保护渠道白名单。
func (s *Server) handleGetLocalChannels(c *gin.Context) {
	var conn model.Connections
	s.cfg.DB.First(&conn, 1)
	localPass, _ := s.cfg.Box.Decrypt(conn.LocalAdminPassEnc)
	localPAT, _ := s.cfg.Box.Decrypt(conn.LocalPATTokenEnc)

	ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
	defer cancel()

	cli := newapi.NewClient(newapi.ClientConfig{
		BaseURL: conn.LocalBaseURL, Username: conn.LocalAdminUser, Password: localPass, PATToken: localPAT, UserID: conn.LocalUserID,
	})
	if _, err := cli.EnsureAuth(ctx); err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "尚未配置有效的目标站管理员凭据: " + err.Error(), "data": []any{}})
		return
	}
	chs, err := cli.ListAllChannels(ctx)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": err.Error(), "data": []any{}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": chs})
}

// handleSyncPreview 同步执行一次零写入 Dry-Run 差异预演并直接返回完整对比报表。
func (s *Server) handleSyncPreview(c *gin.Context) {
	var req struct {
		PurgeAllLegacyTokens bool `json:"purge_all_legacy_tokens"`
	}
	_ = c.ShouldBindJSON(&req)

	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()

	runRec, report, err := s.cfg.Reconciler.RunSync(ctx, engine.SyncOptions{
		TriggerSource:        "dry_run",
		DryRun:               true,
		PurgeAllLegacyTokens: req.PurgeAllLegacyTokens,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error(), "run": runRec})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"run":    runRec,
			"report": report,
		},
	})
}

// handleSyncExecute 异步触发正式的七阶段上下游同步与清理任务，实时进度通过 SSE 推送。
func (s *Server) handleSyncExecute(c *gin.Context) {
	if s.cfg.Reconciler.IsRunning() {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "当前已有同步任务正在运行中"})
		return
	}
	var req struct {
		PurgeAllLegacyTokens bool `json:"purge_all_legacy_tokens"`
	}
	_ = c.ShouldBindJSON(&req)

	go func(purgeAll bool) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		_, _, _ = s.cfg.Reconciler.RunSync(ctx, engine.SyncOptions{
			TriggerSource:        "manual",
			DryRun:               false,
			PurgeAllLegacyTokens: purgeAll,
		})
	}(req.PurgeAllLegacyTokens)

	c.JSON(http.StatusAccepted, gin.H{
		"success": true,
		"message": "已启动后台同步任务，正在实时推送执行日志",
	})
}

// handleSyncPerfOnly 异步启动一次独立的模型健康状态、TTFT、延迟与吞吐指标快速回写任务。
func (s *Server) handleSyncPerfOnly(c *gin.Context) {
	if s.cfg.Reconciler.IsRunning() {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "当前已有任务正在运行中"})
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		_, _ = s.cfg.Reconciler.RunPerfSyncOnly(ctx)
	}()
	c.JSON(http.StatusAccepted, gin.H{
		"success": true,
		"message": "已启动模型状态、延迟与吞吐指标回写任务",
	})
}

// handleSSEStream 建立 Server-Sent Events 长连接：
// 首次连接时以独立事件名 "history" 一次性发送历史快照数组（前端直接覆盖展示且不触发完成回调），
// 后续仅在真正产生新日志时以事件名 "log" 单条增量推送。
func (s *Server) handleSSEStream(c *gin.Context) {
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")

	ch, history, unsub := s.cfg.Broker.Subscribe()
	defer unsub()

	histBytes, _ := json.Marshal(history)
	_, _ = c.Writer.WriteString("event: history\ndata: " + string(histBytes) + "\n\n")
	c.Writer.Flush()

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()

	ctx := c.Request.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case evt, ok := <-ch:
			if !ok {
				return
			}
			b, _ := json.Marshal(evt)
			_, _ = c.Writer.WriteString("event: log\ndata: " + string(b) + "\n\n")
			c.Writer.Flush()
		case <-ticker.C:
			_, _ = c.Writer.WriteString(": keepalive\n\n")
			c.Writer.Flush()
		}
	}
}

// handleListRuns 分页返回最近同步与预演历史记录列表。
func (s *Server) handleListRuns(c *gin.Context) {
	var runs []model.SyncRun
	s.cfg.DB.Select("id, trigger_source, status, added_up_tokens, reused_up_tokens, deleted_up_tokens, created_channels, updated_channels, deleted_local_channels, deleted_local_tokens, normalized_users, synced_groups, synced_models, synced_perf_buckets, upstream_balance_usd, error_message, snapshot_id, duration_ms, created_at").
		Order("id DESC").Limit(50).Find(&runs)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": runs})
}

// handleGetRunDetail 返回单次同步记录详情及完整反序列化后的 DiffReport。
func (s *Server) handleGetRunDetail(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	var run model.SyncRun
	if err := s.cfg.DB.First(&run, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "未找到该同步记录"})
		return
	}
	var report any
	if run.DiffReportJSON != "" {
		_ = json.Unmarshal([]byte(run.DiffReportJSON), &report)
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"run":    run,
			"report": report,
		},
	})
}

// handleListSnapshots 返回最近保存的前置快照列表。
func (s *Server) handleListSnapshots(c *gin.Context) {
	var snaps []model.Snapshot
	s.cfg.DB.Select("id, sync_run_id, note, created_at").Order("id DESC").Find(&snaps)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": snaps})
}

// handleRollbackSnapshot 执行一键快照回滚。
func (s *Server) handleRollbackSnapshot(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	if id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的快照 ID"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()

	runRec, err := s.cfg.Reconciler.RollbackSnapshot(ctx, uint(id))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "回滚成功", "data": runRec})
}

// registerSPA 托管内嵌在二进制中的前端构建产物，并对非 /api 路径回退至 index.html 支持前端路由。
func (s *Server) registerSPA(r *gin.Engine) {
	sub, err := fs.Sub(s.cfg.FrontendFS, "frontend/dist")
	if err != nil {
		return
	}
	r.NoRoute(func(c *gin.Context) {
		reqPath := c.Request.URL.Path
		if strings.HasPrefix(reqPath, "/api/") {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "API 路径不存在"})
			return
		}
		clean := strings.TrimPrefix(path.Clean(reqPath), "/")
		if clean == "" || clean == "." {
			clean = "index.html"
		}
		f, err := sub.Open(clean)
		if err != nil {
			clean = "index.html"
			f, err = sub.Open("index.html")
			if err != nil {
				c.String(http.StatusNotFound, "Frontend bundle not found")
				return
			}
		}
		defer f.Close()
		stat, err := f.Stat()
		if err == nil && stat.IsDir() {
			_ = f.Close()
			clean = "index.html"
			f, err = sub.Open("index.html")
			if err != nil {
				c.String(http.StatusNotFound, "Frontend index not found")
				return
			}
			defer f.Close()
		}
		ctype := mime.TypeByExtension(path.Ext(clean))
		if ctype == "" {
			ctype = "text/html; charset=utf-8"
		}
		c.Header("Content-Type", ctype)
		c.Status(http.StatusOK)
		_, _ = io.Copy(c.Writer, f)
	})
}

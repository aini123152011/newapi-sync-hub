// Package newapi 封装面向 New API v1.0.0-rc 系列的标准化 HTTP 客户端。
// 同时支持上游普通用户态接口（登录、查询余额与定价、分组令牌增删与明文密钥提取）
// 以及本地管理员态接口（系统 Options 读写、多协议聚合渠道增删改、状态启停与路由表修复）。
package newapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// QuotaPerUnit New API 默认 1 美元对应的内部额度单位（500000 = $1.00）。
const QuotaPerUnit = 500000.0

// cachedSession 保存进程级复用的登录会话状态（JWT + CookieJar），
// 避免每小时定时同步或页面刷新重复调用 /api/user/login 导致触发 New API 的
// 409 AUTH_SESSION_LIMIT（并发会话上限）或 429 AUTH_SESSION_ISSUANCE_LIMIT（24h 签发上限）。
type cachedSession struct {
	mu          sync.Mutex
	baseURL     string
	jar         *cookiejar.Jar
	accessToken string
	userID      int
	updatedAt   time.Time
}

var (
	sessionStoreMu sync.Mutex
	sessionStore   = make(map[string]*cachedSession)
)

// sessionCacheKey 根据站点地址、用户名与密码摘要生成唯一会话复用键。
func sessionCacheKey(baseURL, username, password string) string {
	sum := sha256.Sum256([]byte(password))
	return baseURL + "|" + username + "|" + hex.EncodeToString(sum[:8])
}

// getOrCreateSession 获取或创建指定凭据对应的进程级共享会话对象。
func getOrCreateSession(baseURL, username, password string) *cachedSession {
	key := sessionCacheKey(baseURL, username, password)
	sessionStoreMu.Lock()
	defer sessionStoreMu.Unlock()
	if s, ok := sessionStore[key]; ok {
		return s
	}
	jar, _ := cookiejar.New(nil)
	s := &cachedSession{
		baseURL: baseURL,
		jar:     jar,
	}
	sessionStore[key] = s
	return s
}

// LogoutAllCachedSessions 在进程优雅停机时注销全部已缓存的登录会话，避免容器重启后残留僵尸 Session。
func LogoutAllCachedSessions(ctx context.Context) {
	sessionStoreMu.Lock()
	items := make([]*cachedSession, 0, len(sessionStore))
	for k, s := range sessionStore {
		items = append(items, s)
		delete(sessionStore, k)
	}
	sessionStoreMu.Unlock()

	for _, s := range items {
		s.mu.Lock()
		if s.baseURL != "" && (s.accessToken != "" || s.jar != nil) {
			cli := &Client{
				baseURL:     s.baseURL,
				userID:      s.userID,
				accessToken: s.accessToken,
				httpClient: &http.Client{
					Timeout: 5 * time.Second,
					Jar:     s.jar,
				},
			}
			_ = cli.Logout(ctx)
			s.accessToken = ""
		}
		s.mu.Unlock()
	}
}

// Client New API HTTP 接口客户端实例。
type Client struct {
	baseURL     string       // 站点根地址（不含末尾斜杠）
	username    string       // 登录用户名或邮箱
	password    string       // 登录密码
	patToken    string       // 可选静态访问令牌（PAT），优先于账号密码登录
	userID      int          // 鉴权用户 ID（用于注入 New-Api-User 请求头）
	accessToken string       // 登录后动态获取的短期 JWT Access Token
	httpClient  *http.Client // 带 CookieJar 的底层 HTTP 客户端
}

// ClientConfig 客户端初始化配置参数。
type ClientConfig struct {
	BaseURL  string // 目标 New API 地址
	Username string // 登录账号
	Password string // 登录密码
	PATToken string // 可选个人访问令牌（PAT）
	UserID   int    // 用户 ID（使用账号密码登录时会自动覆盖为真实返回 ID）
	Timeout  time.Duration
}

// NewClient 创建并初始化 New API 客户端。
func NewClient(cfg ClientConfig) *Client {
	jar, _ := cookiejar.New(nil)
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 25 * time.Second
	}
	return &Client{
		baseURL:     strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"),
		username:    strings.TrimSpace(cfg.Username),
		password:    cfg.Password,
		patToken:    strings.TrimSpace(cfg.PATToken),
		userID:      cfg.UserID,
		accessToken: strings.TrimSpace(cfg.PATToken),
		httpClient: &http.Client{
			Timeout: timeout,
			Jar:     jar,
		},
	}
}

// apiEnvelope 通用 New API 响应外层包装结构。
type apiEnvelope struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// UserProfile 用户基本信息与额度快照。
type UserProfile struct {
	ID          int     `json:"id"`
	Username    string  `json:"username"`
	Role        int     `json:"role"`
	Group       string  `json:"group"`
	Quota       int64   `json:"quota"`
	UsedQuota   int64   `json:"used_quota"`
	BalanceUSD  float64 `json:"balance_usd"`
}

// PricingModel /api/pricing 接口返回的单个模型定价与分组绑定元数据。
type PricingModel struct {
	ModelName              string   `json:"model_name"`               // 模型标准名称
	VendorID               int      `json:"vendor_id"`                // 供应商 ID
	QuotaType              int      `json:"quota_type"`               // 计费类型：0=按量倍率计费，1=按次固定价格
	ModelRatio             float64  `json:"model_ratio"`              // 按量输入倍率
	ModelPrice             float64  `json:"model_price"`              // 按次固定单价（美元/次）
	OwnerBy                string   `json:"owner_by"`                 // 归属方标识
	CompletionRatio        float64  `json:"completion_ratio"`         // 输出补全倍率
	CacheRatio             *float64 `json:"cache_ratio,omitempty"`    // 提示词缓存读取倍率（可选指针以区分未设置与 0）
	CreateCacheRatio       *float64 `json:"create_cache_ratio,omitempty"` // 缓存创建倍率（可选）
	EnableGroups           []string `json:"enable_groups"`            // 允许访问该模型的分组列表
	SupportedEndpointTypes []string `json:"supported_endpoint_types"` // 支持的接口协议类型（openai / anthropic / gemini 等）
}

// PricingResponse /api/pricing 接口完整响应结构。
type PricingResponse struct {
	Success        bool               `json:"success"`
	Message        string             `json:"message"`
	PricingVersion string             `json:"pricing_version"` // 定价版本指纹
	AutoGroups     []string           `json:"auto_groups"`     // 自动分组降级顺序
	GroupRatio     map[string]float64 `json:"group_ratio"`     // 各分组基础倍率映射
	UsableGroup    map[string]string  `json:"usable_group"`    // 用户可见可用分组及说明映射
	Data           []PricingModel     `json:"data"`            // 全量模型定价清单
}

// TokenItem New API 用户令牌（API Key）实体结构。
type TokenItem struct {
	ID             int    `json:"id"`
	UserID         int    `json:"user_id"`
	Key            string `json:"key"`
	Status         int    `json:"status"` // 1=启用，2=禁用
	Name           string `json:"name"`
	CreatedTime    int64  `json:"created_time"`
	AccessedTime   int64  `json:"accessed_time"`
	ExpiredTime    int64  `json:"expired_time"`    // -1 表示永不过期
	RemainQuota    int64  `json:"remain_quota"`
	UnlimitedQuota bool   `json:"unlimited_quota"` // true 表示无限额度
	UsedQuota      int64  `json:"used_quota"`
	Group          string `json:"group"`           // 绑定的专属分组名
}

// ChannelItem New API 渠道实体结构（对应 type=60 多协议聚合渠道等）。
type ChannelItem struct {
	ID       int      `json:"id,omitempty"`
	Type     int      `json:"type"`               // 渠道类型：60 代表 New API 原生多协议渠道
	Key      string   `json:"key,omitempty"`      // 上游完整 API Key（sk-...）
	Status   int      `json:"status,omitempty"`   // 1=启用，2=手动禁用，3=自动禁用（注意：UpdateChannel 不可传该字段）
	Name     string   `json:"name"`               // 渠道名称
	Weight   uint     `json:"weight,omitempty"`   // 负载均衡权重
	BaseURL  string   `json:"base_url,omitempty"` // 上游网关地址
	Models   string   `json:"models"`             // 逗号分隔的模型名称列表
	Group    string   `json:"group"`              // 绑定的分组（逗号分隔）
	Groups   []string `json:"groups,omitempty"`   // 多分组数组形式
	Tag      string   `json:"tag,omitempty"`      // 托管标识标签（如 sync:upstream）
	Priority int64    `json:"priority,omitempty"` // 渠道路由优先级
	AutoBan  *int     `json:"auto_ban,omitempty"` // 自动禁用开关（1=开启）
}

// OptionItem New API 系统配置键值对。
type OptionItem struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// EnsureAuth 确保客户端已完成鉴权：
// 1. 若配置了静态 PAT 令牌，直接走无状态鉴权（不创建任何登录会话）；
// 2. 若使用账号密码，则优先复用进程级共享会话（JWT + CookieJar）；
// 3. 若短期 JWT 过期（401），优先通过 /api/user/auth/refresh 在原会话内无感续期；
// 4. 仅当无缓存会话或刷新失效时，才执行一次新登录并写入共享缓存，彻底杜绝会话泄露。
func (c *Client) EnsureAuth(ctx context.Context) (*UserProfile, error) {
	if c.baseURL == "" {
		return nil, errors.New("New API 地址未配置")
	}
	if c.patToken != "" {
		c.accessToken = c.patToken
		prof, err := c.GetSelf(ctx)
		if err != nil {
			return nil, fmt.Errorf("PAT 令牌鉴权失败: %w", err)
		}
		if prof.ID > 0 {
			c.userID = prof.ID
		}
		return prof, nil
	}
	if c.username == "" || c.password == "" {
		return nil, errors.New("未配置登录用户名或密码（亦未提供 PAT 令牌）")
	}

	sess := getOrCreateSession(c.baseURL, c.username, c.password)
	sess.mu.Lock()
	defer sess.mu.Unlock()

	// 绑定共享 CookieJar 与已缓存的 JWT，确保后续同实例及跨实例请求复用同一条后端 Session
	c.httpClient.Jar = sess.jar
	if sess.accessToken != "" {
		c.accessToken = sess.accessToken
		if sess.userID > 0 {
			c.userID = sess.userID
		}
		// 1. 尝试直接复用已有会话校验当前用户信息
		if prof, status, err := c.getSelfOnce(ctx); err == nil {
			sess.userID = prof.ID
			sess.updatedAt = time.Now()
			return prof, nil
		} else if status == http.StatusUnauthorized {
			// 2. 短期 JWT 过期时，先尝试用 Refresh Cookie 在原会话内无感刷新（不消耗新 Session 名额）
			if rerr := c.refreshSessionUnlocked(ctx); rerr == nil {
				sess.accessToken = c.accessToken
				if prof2, _, gerr := c.getSelfOnce(ctx); gerr == nil {
					sess.userID = prof2.ID
					sess.updatedAt = time.Now()
					return prof2, nil
				}
			}
			// 3. 刷新失败说明原会话已失效，清理旧缓存并准备重新登录
			_ = c.Logout(ctx)
			freshJar, _ := cookiejar.New(nil)
			sess.jar = freshJar
			sess.accessToken = ""
			c.httpClient.Jar = freshJar
			c.accessToken = ""
		}
	}

	// 无可用缓存会话时执行一次登录并写入共享缓存
	prof, err := c.loginUnlocked(ctx)
	if err != nil {
		return nil, err
	}
	sess.accessToken = c.accessToken
	sess.userID = prof.ID
	sess.updatedAt = time.Now()
	return prof, nil
}

// Login 使用用户名与密码执行登录并更新共享会话缓存。
func (c *Client) Login(ctx context.Context) (*UserProfile, error) {
	if c.username == "" || c.password == "" {
		return nil, errors.New("未配置登录用户名或密码（亦未提供 PAT 令牌）")
	}
	sess := getOrCreateSession(c.baseURL, c.username, c.password)
	sess.mu.Lock()
	defer sess.mu.Unlock()

	c.httpClient.Jar = sess.jar
	prof, err := c.loginUnlocked(ctx)
	if err != nil {
		return nil, err
	}
	sess.accessToken = c.accessToken
	sess.userID = prof.ID
	sess.updatedAt = time.Now()
	return prof, nil
}

// loginUnlocked 执行底层 POST /api/user/login 请求，自动解析新版 JWT 与用户资料（调用方需持有会话锁）。
func (c *Client) loginUnlocked(ctx context.Context) (*UserProfile, error) {
	payload := map[string]string{
		"username": c.username,
		"password": c.password,
	}
	raw, status, err := c.doOnce(ctx, http.MethodPost, "/api/user/login", payload, false)
	if err != nil {
		if status == http.StatusConflict && strings.Contains(err.Error(), "AUTH_SESSION_LIMIT") {
			return nil, fmt.Errorf("触发 New API 并发会话数上限 (409 AUTH_SESSION_LIMIT)，建议在系统设置中改用 PAT 访问令牌或清理旧登录会话；原始错误: %w", err)
		}
		if status == http.StatusTooManyRequests && strings.Contains(err.Error(), "AUTH_SESSION_ISSUANCE_LIMIT") {
			return nil, fmt.Errorf("触发 New API 24h 会话签发频次上限 (429 AUTH_SESSION_ISSUANCE_LIMIT)，建议改用 PAT 访问令牌；原始错误: %w", err)
		}
		return nil, err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("解析登录响应失败: %w", err)
	}
	if !env.Success {
		return nil, fmt.Errorf("登录被拒绝: %s", env.Message)
	}

	// 兼容 New API v1.0.0-rc 新版嵌套结构 {access_token, user: {...}} 与旧版扁平结构
	var nested struct {
		AccessToken string      `json:"access_token"`
		Token       string      `json:"token"`
		User        UserProfile `json:"user"`
		ID          int         `json:"id"`
		Username    string      `json:"username"`
		Role        int         `json:"role"`
		Group       string      `json:"group"`
		Quota       int64       `json:"quota"`
		UsedQuota   int64       `json:"used_quota"`
	}
	if err := json.Unmarshal(env.Data, &nested); err != nil {
		return nil, fmt.Errorf("解析登录用户数据失败: %w", err)
	}

	tok := nested.AccessToken
	if tok == "" {
		tok = nested.Token
	}
	c.accessToken = tok

	prof := nested.User
	if prof.ID == 0 && nested.ID > 0 {
		prof = UserProfile{
			ID:        nested.ID,
			Username:  nested.Username,
			Role:      nested.Role,
			Group:     nested.Group,
			Quota:     nested.Quota,
			UsedQuota: nested.UsedQuota,
		}
	}
	if prof.ID > 0 {
		c.userID = prof.ID
	}
	prof.BalanceUSD = float64(prof.Quota) / QuotaPerUnit
	return &prof, nil
}

// refreshSessionUnlocked 调用 POST /api/user/auth/refresh 利用现有 Refresh Cookie 换取新 JWT，
// 在同一条 user_sessions 记录内续期，不新增并发会话数。
func (c *Client) refreshSessionUnlocked(ctx context.Context) error {
	raw, _, err := c.doOnce(ctx, http.MethodPost, "/api/user/auth/refresh", map[string]any{}, true)
	if err != nil {
		return err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return err
	}
	if !env.Success {
		return fmt.Errorf("刷新令牌被拒绝: %s", env.Message)
	}
	var res struct {
		AccessToken string `json:"access_token"`
		Token       string `json:"token"`
	}
	if err := json.Unmarshal(env.Data, &res); err != nil {
		return err
	}
	tok := res.AccessToken
	if tok == "" {
		tok = res.Token
	}
	if tok == "" {
		return errors.New("刷新响应未返回有效 access_token")
	}
	c.accessToken = tok
	return nil
}

// refreshOrRelogin 当业务请求遭遇 401 时，优先在原会话内刷新 JWT，仅在刷新失败后才重登。
func (c *Client) refreshOrRelogin(ctx context.Context) error {
	if c.patToken != "" || c.username == "" || c.password == "" {
		return errors.New("无账号密码凭据可用于续期")
	}
	sess := getOrCreateSession(c.baseURL, c.username, c.password)
	sess.mu.Lock()
	defer sess.mu.Unlock()

	c.httpClient.Jar = sess.jar
	// 若并发协程已经刷新了更新的 token，直接采用无需重复刷新
	if sess.accessToken != "" && sess.accessToken != c.accessToken {
		c.accessToken = sess.accessToken
		if sess.userID > 0 {
			c.userID = sess.userID
		}
		return nil
	}
	if err := c.refreshSessionUnlocked(ctx); err == nil {
		sess.accessToken = c.accessToken
		sess.updatedAt = time.Now()
		return nil
	}
	_ = c.Logout(ctx)
	freshJar, _ := cookiejar.New(nil)
	sess.jar = freshJar
	sess.accessToken = ""
	c.httpClient.Jar = freshJar
	c.accessToken = ""

	prof, err := c.loginUnlocked(ctx)
	if err != nil {
		return err
	}
	sess.accessToken = c.accessToken
	sess.userID = prof.ID
	sess.updatedAt = time.Now()
	return nil
}

// Logout 注销当前登录会话（优先调用新版 POST /api/user/auth/logout，失败时兼容旧版 GET /api/user/logout）。
func (c *Client) Logout(ctx context.Context) error {
	if c.baseURL == "" || c.patToken != "" {
		return nil
	}
	if _, _, err := c.doOnce(ctx, http.MethodPost, "/api/user/auth/logout", map[string]any{}, true); err == nil {
		return nil
	}
	_, _, err := c.doOnce(ctx, http.MethodGet, "/api/user/logout", nil, true)
	return err
}

// getSelfOnce 执行单次 GET /api/user/self 校验（不触发自动重登），供 EnsureAuth 判定会话有效性。
func (c *Client) getSelfOnce(ctx context.Context) (*UserProfile, int, error) {
	raw, status, err := c.doOnce(ctx, http.MethodGet, "/api/user/self", nil, true)
	if err != nil {
		return nil, status, err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, status, err
	}
	if !env.Success {
		return nil, status, fmt.Errorf("获取用户信息失败: %s", env.Message)
	}
	var prof UserProfile
	if err := json.Unmarshal(env.Data, &prof); err != nil {
		return nil, status, err
	}
	if prof.ID > 0 {
		c.userID = prof.ID
	}
	prof.BalanceUSD = float64(prof.Quota) / QuotaPerUnit
	return &prof, status, nil
}

// GetSelf 调用 GET /api/user/self 查询当前登录账号最新资料与余额。
func (c *Client) GetSelf(ctx context.Context) (*UserProfile, error) {
	raw, err := c.doRaw(ctx, http.MethodGet, "/api/user/self", nil, true)
	if err != nil {
		return nil, err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	if !env.Success {
		return nil, fmt.Errorf("获取用户信息失败: %s", env.Message)
	}
	var prof UserProfile
	if err := json.Unmarshal(env.Data, &prof); err != nil {
		return nil, err
	}
	if prof.ID > 0 {
		c.userID = prof.ID
	}
	prof.BalanceUSD = float64(prof.Quota) / QuotaPerUnit
	return &prof, nil
}

// GetPricing 调用 GET /api/pricing 获取站点完整分组定义、分组倍率与全部模型四维定价。
func (c *Client) GetPricing(ctx context.Context) (*PricingResponse, error) {
	raw, err := c.doRaw(ctx, http.MethodGet, "/api/pricing", nil, true)
	if err != nil {
		return nil, err
	}
	var res PricingResponse
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("解析 /api/pricing 响应失败: %w", err)
	}
	if !res.Success {
		return nil, fmt.Errorf("拉取 /api/pricing 失败: %s", res.Message)
	}
	return &res, nil
}

// ListAllTokens 分页遍历 GET /api/token/ 拉取当前账号下的全部 API 令牌列表。
func (c *Client) ListAllTokens(ctx context.Context) ([]TokenItem, error) {
	var all []TokenItem
	seen := make(map[int]struct{})
	// 注意：New API 部分版本页码从 1 开始，部分兼容 p=0；此处使用 p=1&size=100 标准分页遍历
	for page := 1; page <= 20; page++ {
		path := fmt.Sprintf("/api/token/?p=%d&size=100&page_size=100", page)
		raw, err := c.doRaw(ctx, http.MethodGet, path, nil, true)
		if err != nil {
			return nil, err
		}
		var env apiEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return nil, err
		}
		if !env.Success {
			return nil, fmt.Errorf("获取令牌列表失败: %s", env.Message)
		}

		items, total := parsePaginatedList[TokenItem](env.Data)
		if len(items) == 0 {
			break
		}
		added := 0
		for _, it := range items {
			if _, ok := seen[it.ID]; !ok {
				seen[it.ID] = struct{}{}
				all = append(all, it)
				added++
			}
		}
		if added == 0 || (total > 0 && len(all) >= total) || len(items) < 100 {
			break
		}
	}
	return all, nil
}

// CreateGroupToken 在指定分组下创建无限额度、永不过期的专属 API 令牌。
func (c *Client) CreateGroupToken(ctx context.Context, name, group string) error {
	if len(name) > 48 {
		name = name[:48]
	}
	payload := map[string]any{
		"name":                 name,
		"group":                group,
		"unlimited_quota":      true,
		"expired_time":         -1,
		"remain_quota":         500000,
		"model_limits_enabled": false,
		"model_limits":         "",
		"allow_ips":            "",
	}
	raw, err := c.doRaw(ctx, http.MethodPost, "/api/token/", payload, true)
	if err != nil {
		return err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return err
	}
	if !env.Success {
		return fmt.Errorf("创建分组 [%s] 令牌失败: %s", group, env.Message)
	}
	return nil
}

// FetchTokenPlainKey 调用 POST /api/token/{id}/key 提取打码令牌的完整明文密钥，并统一规范化为 sk- 前缀。
func (c *Client) FetchTokenPlainKey(ctx context.Context, tokenID int) (string, error) {
	path := fmt.Sprintf("/api/token/%d/key", tokenID)
	raw, err := c.doRaw(ctx, http.MethodPost, path, map[string]any{}, true)
	if err != nil {
		return "", err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", err
	}
	if !env.Success {
		return "", fmt.Errorf("获取令牌 #%d 明文密钥失败: %s", tokenID, env.Message)
	}

	var keyStr string
	var obj struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(env.Data, &obj); err == nil && obj.Key != "" {
		keyStr = obj.Key
	} else {
		_ = json.Unmarshal(env.Data, &keyStr)
	}
	keyStr = strings.TrimSpace(keyStr)
	if keyStr == "" || strings.Contains(keyStr, "*") {
		return "", fmt.Errorf("令牌 #%d 返回的密钥为空或仍处于脱敏状态", tokenID)
	}
	if !strings.HasPrefix(keyStr, "sk-") {
		keyStr = "sk-" + keyStr
	}
	return keyStr, nil
}

// DeleteToken 调用 DELETE /api/token/{id} 硬删除指定的令牌。
func (c *Client) DeleteToken(ctx context.Context, tokenID int) error {
	path := fmt.Sprintf("/api/token/%d", tokenID)
	raw, err := c.doRaw(ctx, http.MethodDelete, path, nil, true)
	if err != nil {
		return err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return err
	}
	if !env.Success {
		return fmt.Errorf("删除令牌 #%d 失败: %s", tokenID, env.Message)
	}
	return nil
}

// GetOptions 调用本地管理员接口 GET /api/option/ 读取全部系统配置项。
func (c *Client) GetOptions(ctx context.Context) (map[string]string, error) {
	raw, err := c.doRaw(ctx, http.MethodGet, "/api/option/", nil, true)
	if err != nil {
		return nil, err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	if !env.Success {
		return nil, fmt.Errorf("读取系统 Options 失败: %s", env.Message)
	}
	var list []OptionItem
	if err := json.Unmarshal(env.Data, &list); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(list))
	for _, it := range list {
		out[it.Key] = it.Value
	}
	return out, nil
}

// UpdateOption 调用本地管理员接口 PUT /api/option/ 更新单项配置并触发本地内存缓存实时刷新。
func (c *Client) UpdateOption(ctx context.Context, key, value string) error {
	payload := map[string]any{
		"key":   key,
		"value": value,
	}
	raw, err := c.doRaw(ctx, http.MethodPut, "/api/option/", payload, true)
	if err != nil {
		return err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return err
	}
	if !env.Success {
		return fmt.Errorf("更新配置 [%s] 失败: %s", key, env.Message)
	}
	return nil
}

// ListAllChannels 分页遍历 GET /api/channel/ 拉取本地全部渠道列表（关闭 tag_mode 以获取扁平明细）。
func (c *Client) ListAllChannels(ctx context.Context) ([]ChannelItem, error) {
	var all []ChannelItem
	seen := make(map[int]struct{})
	for page := 1; page <= 30; page++ {
		q := url.Values{}
		q.Set("p", strconv.Itoa(page))
		q.Set("page_size", "100")
		q.Set("tag_mode", "false")
		q.Set("id_sort", "true")
		raw, err := c.doRaw(ctx, http.MethodGet, "/api/channel/?"+q.Encode(), nil, true)
		if err != nil {
			return nil, err
		}
		var env apiEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return nil, err
		}
		if !env.Success {
			return nil, fmt.Errorf("获取本地渠道列表失败: %s", env.Message)
		}
		items, total := parsePaginatedList[ChannelItem](env.Data)
		if len(items) == 0 {
			break
		}
		added := 0
		for _, ch := range items {
			if _, ok := seen[ch.ID]; !ok {
				seen[ch.ID] = struct{}{}
				all = append(all, ch)
				added++
			}
		}
		if added == 0 || (total > 0 && len(all) >= total) || len(items) < 100 {
			break
		}
	}
	return all, nil
}

// CreateChannel 按 New API v1.0.0-rc AddChannelRequest 契约（mode="single"）创建新渠道。
func (c *Client) CreateChannel(ctx context.Context, ch ChannelItem) error {
	autoBan := 1
	if ch.AutoBan == nil {
		ch.AutoBan = &autoBan
	}
	if len(ch.Groups) == 0 && ch.Group != "" {
		ch.Groups = []string{ch.Group}
	}
	payload := map[string]any{
		"mode": "single",
		"channel": map[string]any{
			"name":     ch.Name,
			"type":     ch.Type,
			"key":      ch.Key,
			"base_url": ch.BaseURL,
			"models":   ch.Models,
			"group":    ch.Group,
			"groups":   ch.Groups,
			"tag":      ch.Tag,
			"priority": ch.Priority,
			"weight":   ch.Weight,
			"auto_ban": *ch.AutoBan,
		},
	}
	raw, err := c.doRaw(ctx, http.MethodPost, "/api/channel/", payload, true)
	if err != nil {
		return err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return err
	}
	if !env.Success {
		return fmt.Errorf("新建渠道 [%s] 失败: %s", ch.Name, env.Message)
	}
	return nil
}

// UpdateChannel 调用 PUT /api/channel/ 就地更新已有渠道（严格剔除 status 字段以符合 New API 校验规范）。
func (c *Client) UpdateChannel(ctx context.Context, ch ChannelItem) error {
	if len(ch.Groups) == 0 && ch.Group != "" {
		ch.Groups = []string{ch.Group}
	}
	payload := map[string]any{
		"id":       ch.ID,
		"name":     ch.Name,
		"type":     ch.Type,
		"base_url": ch.BaseURL,
		"models":   ch.Models,
		"group":    ch.Group,
		"groups":   ch.Groups,
		"tag":      ch.Tag,
	}
	if strings.TrimSpace(ch.Key) != "" {
		payload["key"] = ch.Key
	}
	raw, err := c.doRaw(ctx, http.MethodPut, "/api/channel/", payload, true)
	if err != nil {
		return err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return err
	}
	if !env.Success {
		return fmt.Errorf("更新渠道 #%d [%s] 失败: %s", ch.ID, ch.Name, env.Message)
	}
	return nil
}

// UpdateChannelStatus 调用 POST /api/channel/{id}/status 独立切换渠道启用/禁用状态（1=启用，2=禁用）。
func (c *Client) UpdateChannelStatus(ctx context.Context, id, status int) error {
	path := fmt.Sprintf("/api/channel/%d/status", id)
	raw, err := c.doRaw(ctx, http.MethodPost, path, map[string]int{"status": status}, true)
	if err != nil {
		return err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return err
	}
	if !env.Success {
		return fmt.Errorf("更新渠道 #%d 状态失败: %s", id, env.Message)
	}
	return nil
}

// DeleteChannel 调用 DELETE /api/channel/{id} 硬删除指定本地渠道。
func (c *Client) DeleteChannel(ctx context.Context, id int) error {
	path := fmt.Sprintf("/api/channel/%d", id)
	raw, err := c.doRaw(ctx, http.MethodDelete, path, nil, true)
	if err != nil {
		return err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return err
	}
	if !env.Success {
		return fmt.Errorf("删除渠道 #%d 失败: %s", id, env.Message)
	}
	return nil
}

// FixChannelsAbilities 调用 POST /api/channel/fix 触发本地 New API 重建 abilities 模型路由索引表与内存缓存。
func (c *Client) FixChannelsAbilities(ctx context.Context) error {
	raw, err := c.doRaw(ctx, http.MethodPost, "/api/channel/fix", map[string]any{}, true)
	if err != nil {
		return err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return err
	}
	if !env.Success {
		return fmt.Errorf("重建渠道路由表失败: %s", env.Message)
	}
	return nil
}

// isTransientNetErr 判断错误是否属于目标站容器重启或短暂网络抖动引起的可重试传输层异常。
func isTransientNetErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "connection reset by peer") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "unexpected eof") ||
		errors.Is(err, io.EOF)
}

// doRaw 发送底层 JSON 请求并自动附加鉴权头：
// 1. 若遇到目标站重启/短暂断连（connection refused / EOF 等），自动退避重试最多 3 次；
// 2. 若收到 401 且配有账号密码，优先刷新令牌续期，失败再重登。
func (c *Client) doRaw(ctx context.Context, method, path string, body any, withAuth bool) ([]byte, error) {
	backoffs := []time.Duration{2 * time.Second, 3 * time.Second, 4 * time.Second}
	var (
		raw    []byte
		status int
		err    error
	)
	for attempt := 0; attempt <= len(backoffs); attempt++ {
		raw, status, err = c.doOnce(ctx, method, path, body, withAuth)
		if err == nil || status != 0 || !isTransientNetErr(err) || attempt == len(backoffs) {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoffs[attempt]):
		}
	}
	if err != nil && status == http.StatusUnauthorized && withAuth && c.patToken == "" && c.username != "" {
		if rerr := c.refreshOrRelogin(ctx); rerr == nil {
			raw, _, err = c.doOnce(ctx, method, path, body, withAuth)
		}
	}
	return raw, err
}

// doOnce 执行单次 HTTP 请求并检查状态码（对 auth/refresh 与 auth/logout 自动附加同源 Origin 头以通过安全校验）。
func (c *Client) doOnce(ctx context.Context, method, path string, body any, withAuth bool) ([]byte, int, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "NewAPI-Sync-Hub/1.0")
	req.Header.Set("Accept", "application/json")
	if method != http.MethodGet && c.baseURL != "" {
		// New API 在 SESSION_COOKIE_SECURE=true 模式下对 /api/user/auth/refresh 与 logout 执行严格同源 Origin 校验
		if u, uerr := url.Parse(c.baseURL); uerr == nil && u.Scheme != "" && u.Host != "" {
			req.Header.Set("Origin", u.Scheme+"://"+u.Host)
		}
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if withAuth {
		if c.accessToken != "" {
			req.Header.Set("Authorization", "Bearer "+c.accessToken)
		}
		if c.userID > 0 {
			req.Header.Set("New-Api-User", strconv.Itoa(c.userID))
		}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(data))
		if len(msg) > 240 {
			msg = msg[:240]
		}
		return nil, resp.StatusCode, fmt.Errorf("HTTP %d (%s %s): %s", resp.StatusCode, method, path, msg)
	}
	return data, resp.StatusCode, nil
}

// parsePaginatedList 兼容解析 New API 分页结构 {items: [...], total: N} 与直接数组结构 [...]。
func parsePaginatedList[T any](raw json.RawMessage) ([]T, int) {
	var pageObj struct {
		Items []T `json:"items"`
		Data  []T `json:"data"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(raw, &pageObj); err == nil && (pageObj.Items != nil || pageObj.Data != nil) {
		if pageObj.Items != nil {
			return pageObj.Items, pageObj.Total
		}
		return pageObj.Data, pageObj.Total
	}
	var arr []T
	if err := json.Unmarshal(raw, &arr); err == nil {
		return arr, len(arr)
	}
	return nil, 0
}

// Package model 定义 Sync-Hub 自有 SQLite 数据库的核心表结构与初始化迁移逻辑。
// 包含全局调度与清理设置、性能指标同步策略、上下游连接凭据（含跨服务器 SSH 隧道配置）、
// 单分组加价策略、资源绑定映射、同步执行记录与前置快照表。
package model

import (
	"os"
	"path/filepath"
	"time"

	"newapi-sync-hub/internal/crypto"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// SystemSettings 全局调度、默认加价、硬删除开关、模型性能同步及风控告警配置表（单行配置，主键 ID=1）。
type SystemSettings struct {
	ID                      uint      `gorm:"primaryKey" json:"id"`                                                   // 主键（固定为 1）
	CronExpr                string    `gorm:"size:64;not null;default:'0 * * * *'" json:"cron_expr"`                  // 定时同步 Cron 表达式，默认每 1 小时整点执行
	SchedulerEnabled        bool      `gorm:"not null;default:true" json:"scheduler_enabled"`                         // 是否启用后台定时同步调度器
	GlobalGroupMultiplier   float64   `gorm:"not null;default:1.0" json:"global_group_multiplier"`                    // 全局默认分组倍率加价乘数（如 1.2 表示统一加价 20%）
	GlobalModelMultiplier   float64   `gorm:"not null;default:1.0" json:"global_model_multiplier"`                    // 全局模型基础价格乘数（默认 1.0，即 1:1 锚定上游）
	ChannelNameTemplate     string    `gorm:"size:128;not null;default:'上游({group})'" json:"channel_name_template"` // 目标站自动创建渠道的命名模板，{group} 替换为分组名
	PurgeUpstreamOldTokens  bool      `gorm:"not null;default:true" json:"purge_upstream_old_tokens"`                 // 是否直接硬删除上游账号下已失效/空模型/重复的旧令牌
	PurgeLocalOldChannels   bool      `gorm:"not null;default:true" json:"purge_local_old_channels"`                  // 是否直接硬删除目标站非托管旧渠道及下线分组渠道
	PurgeLocalInvalidTokens bool      `gorm:"not null;default:true" json:"purge_local_invalid_tokens"`                // 是否直接硬删除目标站绑定在失效分组上的用户令牌
	ProtectedChannelIDsJSON string    `gorm:"type:text;not null;default:'[]'" json:"protected_channel_ids_json"`      // 受保护不被硬删除的渠道 ID 列表（JSON 数组字符串）
	SyncPerfMetrics         bool      `gorm:"not null;default:true" json:"sync_perf_metrics"`                         // 是否同步上游模型健康状态、首字延迟(TTFT)、总延迟与吞吐(TPS)至目标库 perf_metrics 表
	PerfSyncMode            string    `gorm:"size:32;not null;default:'fill_empty'" json:"perf_sync_mode"`            // 性能指标写入模式：fill_empty（仅补齐无本地真实流量空桶）| overwrite（全量对齐覆盖）
	PerfSyncHours           int       `gorm:"not null;default:24" json:"perf_sync_hours"`                             // 每次同步拉取的上游性能时间窗口（小时，默认 24 小时）
	PerfRTTOffsetMs         int       `gorm:"not null;default:0" json:"perf_rtt_offset_ms"`                           // 叠加到延迟与 TTFT 上的跨机网络 RTT 补偿毫秒数（默认 0）
	MinModelsCircuitBreaker int       `gorm:"not null;default:10" json:"min_models_circuit_breaker"`                  // 最小模型数熔断阈值（上游返回模型少于该值时中止同步防误删）
	MaxPriceSpikeRatio      float64   `gorm:"not null;default:5.0" json:"max_price_spike_ratio"`                      // 单模型价格异常暴涨告警倍数阈值
	UpstreamBalanceWarnUSD  float64   `gorm:"not null;default:5.0" json:"upstream_balance_warn_usd"`                  // 上游账号余额不足告警阈值（美元）
	WebhookURL              string    `gorm:"size:512" json:"webhook_url"`                                            // 变更摘要与异常告警推送 Webhook 地址（支持 Server酱/飞书/钉钉/企微/通用 JSON）
	UpdatedAt               time.Time `json:"updated_at"`                                                             // 最后更新时间
}

// Connections 上游源站与目标 New API 的连接凭据表（含异地独立部署时的内置 SSH 数据库加密隧道配置）。
type Connections struct {
	ID                uint      `gorm:"primaryKey" json:"id"`                                         // 主键（固定为 1）
	UpBaseURL         string    `gorm:"size:256;not null" json:"up_base_url"`                         // 上游 New API 基础地址（如 https://upstream.example.com）
	UpUsername        string    `gorm:"size:128" json:"up_username"`                                  // 上游登录账号/邮箱
	UpPasswordEnc     string    `gorm:"type:text" json:"-"`                                           // 上游登录密码（AES-256-GCM 密文）
	UpAccessTokenEnc  string    `gorm:"type:text" json:"-"`                                           // 上游可选 PAT 访问令牌（AES-256-GCM 密文）
	UpUserID          int       `json:"up_user_id"`                                                   // 上游用户 ID（登录后自动识别缓存）
	LocalBaseURL      string    `gorm:"size:256;not null" json:"local_base_url"`                      // 目标 New API 地址（同机内网 http://new-api:3000 或异地公网 HTTPS 地址）
	LocalAdminUser    string    `gorm:"size:128" json:"local_admin_user"`                             // 目标站 Root 管理员用户名
	LocalAdminPassEnc string    `gorm:"type:text" json:"-"`                                           // 目标站 Root 管理员密码（AES-256-GCM 密文）
	LocalPATTokenEnc  string    `gorm:"type:text" json:"-"`                                           // 目标站可选管理员个人访问令牌 PAT（AES-256-GCM 密文）
	LocalUserID       int       `gorm:"not null;default:1" json:"local_user_id"`                      // 目标站 Root 管理员用户 ID（默认 1）
	LocalPGDSNEnc     string    `gorm:"type:text" json:"-"`                                           // 目标站 PostgreSQL 连接串密文（支持填写容器名如 new-api-postgres）
	SSHEnabled        bool      `gorm:"not null;default:false" json:"ssh_enabled"`                    // 异地部署开关：是否通过内置 SSH 加密隧道连接目标站 PostgreSQL（无需开放 5432 端口）
	SSHHost           string    `gorm:"size:256" json:"ssh_host"`                                     // 目标数据库所在服务器 SSH 公网 IP 或域名
	SSHPort           int       `gorm:"not null;default:22" json:"ssh_port"`                          // 目标服务器 SSH 端口（默认 22）
	SSHUser           string    `gorm:"size:128;not null;default:'root'" json:"ssh_user"`             // 目标服务器 SSH 登录用户名
	SSHAuthType       string    `gorm:"size:32;not null;default:'password'" json:"ssh_auth_type"`     // SSH 认证方式：password（密码）| key（PEM 私钥）
	SSHPasswordEnc    string    `gorm:"type:text" json:"-"`                                           // SSH 登录密码（AES-256-GCM 密文）
	SSHPrivateKeyEnc  string    `gorm:"type:text" json:"-"`                                           // SSH 私钥 PEM 内容（AES-256-GCM 密文）
	SSHPassphraseEnc  string    `gorm:"type:text" json:"-"`                                           // SSH 私钥口令（可选，AES-256-GCM 密文）
	LastPricingHash   string    `gorm:"size:128" json:"last_pricing_hash"`                            // 最近一次成功同步的上游定价指纹哈希
	UpdatedAt         time.Time `json:"updated_at"`                                                   // 最后更新时间
}

// GroupPolicy 单个上游分组的目标站同步开关、独立加价规则与展示覆盖配置表。
type GroupPolicy struct {
	GroupName          string    `gorm:"primaryKey;size:128" json:"group_name"`                  // 分组唯一名称（对应上游 usable_group 键名）
	Enabled            bool      `gorm:"not null;default:true" json:"enabled"`                   // 是否同步并启用该分组（关闭时自动清理该组上下游令牌与渠道）
	PricingMode        string    `gorm:"size:32;not null;default:'inherit'" json:"pricing_mode"` // 加价模式：inherit（跟随全局）| multiplier（独立乘数）| fixed（固定倍率）
	CustomMultiplier   float64   `gorm:"not null;default:1.0" json:"custom_multiplier"`          // 当模式为 multiplier 时生效的独立加价乘数
	FixedRatio         float64   `gorm:"not null;default:1.0" json:"fixed_ratio"`                // 当模式为 fixed 时生效的目标站锁定分组倍率
	CustomDescription  string    `gorm:"size:256" json:"custom_description"`                     // 自定义分组展示说明（留空则沿用上游原始说明）
	UpstreamDesc       string    `gorm:"size:256" json:"upstream_desc"`                          // 最近一次拉取到的上游分组说明
	InAutoGroups       bool      `gorm:"not null;default:false" json:"in_auto_groups"`           // 是否将该分组纳入目标站 AutoGroups 自动降级路由链
	AutoGroupPriority  int       `gorm:"not null;default:100" json:"auto_group_priority"`        // AutoGroups 排序优先级（数字越小优先级越高）
	ModelBlacklistGlob string    `gorm:"size:512" json:"model_blacklist_glob"`                   // 分组内模型黑名单过滤规则（逗号分隔，支持 * 通配符）
	CustomBaseURL      string    `gorm:"size:256" json:"custom_base_url"`                        // 单分组独立上游地址覆盖（留空走全局上游地址；生图/长思考可单独设为直连域名防 524）
	LastUpstreamRatio  float64   `gorm:"not null;default:1.0" json:"last_upstream_ratio"`        // 最近一次检测到的上游原始分组倍率
	LastEffectiveRatio float64   `gorm:"not null;default:1.0" json:"last_effective_ratio"`       // 按当前策略计算出的目标站最终生效分组倍率
	LastModelCount     int       `gorm:"not null;default:0" json:"last_model_count"`             // 最近一次该分组下包含的有效模型数量
	ModelsJSON         string    `gorm:"type:text" json:"models_json"`                           // 该分组下有效模型名称列表（JSON 数组字符串）
	UpdatedAt          time.Time `json:"updated_at"`                                             // 最后更新时间
}

// ResourceBinding 记录每个活跃分组在上游对应的 Token 与在目标站对应的 Channel 映射状态。
type ResourceBinding struct {
	GroupName         string    `gorm:"primaryKey;size:128" json:"group_name"` // 分组名称
	UpstreamTokenID   int       `json:"upstream_token_id"`                     // 上游 New API 中的 Token ID
	UpstreamTokenName string    `gorm:"size:128" json:"upstream_token_name"`   // 上游 Token 名称
	UpstreamKeyEnc    string    `gorm:"type:text" json:"-"`                    // 上游完整明文 sk-... 密钥（AES-256-GCM 密文缓存）
	UpstreamKeyMasked string    `gorm:"size:64" json:"upstream_key_masked"`    // 脱敏后的密钥摘要（供前端界面核对展示）
	LocalChannelID    int       `json:"local_channel_id"`                      // 目标站 New API 中对应的渠道 ID
	LocalChannelName  string    `gorm:"size:128" json:"local_channel_name"`    // 目标站渠道名称
	SyncedAt          time.Time `json:"synced_at"`                             // 最近同步绑定时间
}

// SyncRun 单次同步或 Dry-Run 预演的审计记录与统计指标表。
type SyncRun struct {
	ID                   uint      `gorm:"primaryKey" json:"id"`                   // 运行记录 ID
	TriggerSource        string    `gorm:"size:32;not null" json:"trigger_source"` // 触发来源：cron | manual | dry_run | rollback | perf_only
	Status               string    `gorm:"size:32;not null" json:"status"`         // 执行状态：running | success | failed | aborted_by_guard
	AddedUpTokens        int       `json:"added_up_tokens"`                        // 本次新建上游令牌数
	ReusedUpTokens       int       `json:"reused_up_tokens"`                       // 本次复用上游令牌数
	DeletedUpTokens      int       `json:"deleted_up_tokens"`                      // 本次硬删除上游旧令牌数
	CreatedChannels      int       `json:"created_channels"`                       // 本次目标站新建渠道数
	UpdatedChannels      int       `json:"updated_channels"`                       // 本次目标站就地更新渠道数
	DeletedLocalChannels int       `json:"deleted_local_channels"`                 // 本次目标站硬删除旧渠道数
	DeletedLocalTokens   int       `json:"deleted_local_tokens"`                   // 本次目标站硬删除失效用户令牌数
	NormalizedUsers      int       `json:"normalized_users"`                       // 本次归位至 default 分组的用户数
	SyncedGroups         int       `json:"synced_groups"`                          // 同步生效的分组总数
	SyncedModels         int       `json:"synced_models"`                          // 同步生效的模型总数
	SyncedPerfBuckets    int       `json:"synced_perf_buckets"`                    // 本次同步回写至目标站 perf_metrics 表的分时状态/延迟/吞吐桶条数
	UpstreamBalanceUSD   float64   `json:"upstream_balance_usd"`                   // 同步时检测到的上游账户剩余额度（美元）
	DiffReportJSON       string    `gorm:"type:text" json:"diff_report_json"`      // 结构化差异详情报表（JSON 字符串）
	ErrorMessage         string    `gorm:"type:text" json:"error_message"`         // 失败或熔断原因说明
	SnapshotID           uint      `json:"snapshot_id"`                            // 关联的同步前快照 ID（为 0 表示无快照）
	DurationMs           int64     `json:"duration_ms"`                            // 本次执行耗时（毫秒）
	CreatedAt            time.Time `json:"created_at"`                             // 触发时间
}

// Snapshot 正式写入覆盖前自动导出的目标站配置与渠道备份快照，用于一键回滚。
type Snapshot struct {
	ID                uint      `gorm:"primaryKey" json:"id"`                // 快照 ID
	SyncRunID         uint      `gorm:"index" json:"sync_run_id"`            // 关联的同步运行记录 ID
	Note              string    `gorm:"size:256" json:"note"`                // 快照备注描述
	LocalOptionsJSON  string    `gorm:"type:text" json:"local_options_json"` // 覆盖前核心计费与分组 Options 备份（JSON）
	LocalChannelsJSON string    `gorm:"type:text" json:"local_channels_json"` // 变更前渠道列表元数据备份（JSON）
	CreatedAt         time.Time `json:"created_at"`                          // 快照创建时间
}

// InitDB 初始化 SQLite 数据库（启用 WAL 高并发读写模式），完成自动增量表结构迁移与初始默认配置写入。
func InitDB(dataDir string, box *crypto.Box) (*gorm.DB, error) {
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dataDir, "sync-hub.db")
	dsn := dbPath + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Warn),
	})
	if err != nil {
		return nil, err
	}
	if err := db.AutoMigrate(
		&SystemSettings{},
		&Connections{},
		&GroupPolicy{},
		&ResourceBinding{},
		&SyncRun{},
		&Snapshot{},
	); err != nil {
		return nil, err
	}

	// 若首次启动，初始化默认全局调度、清理与模型性能同步配置
	var count int64
	db.Model(&SystemSettings{}).Count(&count)
	if count == 0 {
		db.Create(&SystemSettings{
			ID:                      1,
			CronExpr:                "0 * * * *",
			SchedulerEnabled:        true,
			GlobalGroupMultiplier:   1.0,
			GlobalModelMultiplier:   1.0,
			ChannelNameTemplate:     "上游({group})",
			PurgeUpstreamOldTokens:  true,
			PurgeLocalOldChannels:   true,
			PurgeLocalInvalidTokens: true,
			ProtectedChannelIDsJSON: "[]",
			SyncPerfMetrics:         true,
			PerfSyncMode:            "fill_empty",
			PerfSyncHours:           24,
			PerfRTTOffsetMs:         0,
			MinModelsCircuitBreaker: 10,
			MaxPriceSpikeRatio:      5.0,
			UpstreamBalanceWarnUSD:  5.0,
		})
	} else {
		// 对已存在的旧表记录补充新增列的合理默认值
		db.Model(&SystemSettings{}).Where("id = 1 AND (perf_sync_mode = '' OR perf_sync_mode IS NULL)").Updates(map[string]any{
			"sync_perf_metrics": true,
			"perf_sync_mode":    "fill_empty",
			"perf_sync_hours":   24,
		})
	}

	// 若首次启动，结合环境变量预填上下游默认连接参数
	db.Model(&Connections{}).Count(&count)
	if count == 0 {
		upURL := envOr("DEFAULT_UPSTREAM_URL", "https://upstream.example.com")
		upUser := envOr("DEFAULT_UPSTREAM_USER", "")
		upPassEnc, _ := box.Encrypt(os.Getenv("DEFAULT_UPSTREAM_PASS"))
		localURL := envOr("DEFAULT_LOCAL_API_URL", "http://new-api:3000")
		localUser := envOr("DEFAULT_LOCAL_ADMIN_USER", "admin")
		localPassEnc, _ := box.Encrypt(os.Getenv("DEFAULT_LOCAL_ADMIN_PASS"))
		localPATEnc, _ := box.Encrypt(os.Getenv("DEFAULT_LOCAL_PAT"))
		localPGDSNEnc, _ := box.Encrypt(os.Getenv("DEFAULT_LOCAL_PG_DSN"))
		db.Create(&Connections{
			ID:                1,
			UpBaseURL:         upURL,
			UpUsername:        upUser,
			UpPasswordEnc:     upPassEnc,
			LocalBaseURL:      localURL,
			LocalAdminUser:    localUser,
			LocalAdminPassEnc: localPassEnc,
			LocalPATTokenEnc:  localPATEnc,
			LocalUserID:       1,
			LocalPGDSNEnc:     localPGDSNEnc,
			SSHPort:           22,
			SSHUser:           "root",
			SSHAuthType:       "password",
		})
	}
	return db, nil
}

// envOr 读取指定环境变量，为空时返回默认值。
func envOr(k, fallback string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return fallback
}

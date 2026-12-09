// Package engine 实现 NewAPI-Sync-Hub 的核心业务逻辑：
// 1. 多模式分组加价与黑名单过滤策略计算；
// 2. 上游分组、四维模型定价与 24h 模型健康/延迟/吞吐状态的在线发现；
// 3. 七阶段声明式同步、上下游硬删除与分时性能指标（perf_metrics）并发回写协调器（支持同机内网与跨服务器 SSH 隧道）。
package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"newapi-sync-hub/internal/crypto"
	"newapi-sync-hub/internal/localpg"
	"newapi-sync-hub/internal/model"
	"newapi-sync-hub/internal/newapi"
	"newapi-sync-hub/internal/notify"
	"newapi-sync-hub/internal/sse"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ManagedChannelTag 目标站托管渠道统一标识标签。
const ManagedChannelTag = "sync:upstream"

// ChannelTypeNewAPI New API 原生多协议聚合渠道类型编号（60）。
const ChannelTypeNewAPI = 60

// SyncOptions 触发同步或预演时的控制参数。
type SyncOptions struct {
	TriggerSource        string `json:"trigger_source"`          // 触发源：cron | manual | dry_run
	DryRun               bool   `json:"dry_run"`                 // 为 true 时仅计算并返回完整 Diff 报表，不执行任何写/删操作
	PurgeAllLegacyTokens bool   `json:"purge_all_legacy_tokens"` // 为 true 时一次性清空目标库全部历史用户令牌
}

// GroupRatioDiff 单个分组在同步前后的倍率变化明细。
type GroupRatioDiff struct {
	GroupName     string  `json:"group_name"`     // 分组名称
	Description   string  `json:"description"`    // 生效分组说明
	UpstreamRatio float64 `json:"upstream_ratio"` // 上游原始倍率
	OldLocalRatio float64 `json:"old_local_ratio"` // 变更前本地倍率（0 表示新增分组）
	NewLocalRatio float64 `json:"new_local_ratio"` // 计算后的目标站生效倍率
	PricingMode   string  `json:"pricing_mode"`   // 计费模式：inherit | multiplier | fixed
	ModelCount    int     `json:"model_count"`    // 该分组包含的有效模型数量
	Action        string  `json:"action"`         // 动作类型：add | update | unchanged
}

// ResourceActionItem 渠道或令牌增删改动作摘要项。
type ResourceActionItem struct {
	ID     int    `json:"id,omitempty"`    // 资源 ID（新建时为 0）
	Name   string `json:"name"`            // 资源名称
	Group  string `json:"group,omitempty"` // 关联分组名
	Reason string `json:"reason"`          // 变更或硬删除原因说明
}

// DiffReport Dry-Run 预演与正式同步生成的完整结构化变更差异报告。
type DiffReport struct {
	UpstreamUser           string                      `json:"upstream_user"`             // 上游账号用户名
	UpstreamBalanceUSD     float64                     `json:"upstream_balance_usd"`      // 上游当前余额（美元）
	ActiveGroupCount       int                         `json:"active_group_count"`        // 本次同步的有效分组总数
	TotalModelCount        int                         `json:"total_model_count"`         // 本次同步的模型总数
	PerfSyncEnabled        bool                        `json:"perf_sync_enabled"`         // 是否开启了模型状态/延迟/吞吐指标同步
	PerfSyncMode           string                      `json:"perf_sync_mode"`            // 性能指标写入模式：fill_empty | overwrite
	PerfGlobalSummary      *newapi.PerfAggregate       `json:"perf_global_summary"`       // 上游近 24h 全站平均延迟、成功率与 TPS 汇总
	RemovedLocalGroups     []string                    `json:"removed_local_groups"`      // 即将从目标站移除的旧分组列表
	GroupDiffs             []GroupRatioDiff            `json:"group_diffs"`               // 各有效分组倍率与状态对比明细
	UpstreamTokensToCreate []ResourceActionItem        `json:"upstream_tokens_to_create"` // 上游即将自动新建的分组令牌
	UpstreamTokensReused   []ResourceActionItem        `json:"upstream_tokens_reused"`    // 上游直接复用的有效分组令牌
	UpstreamTokensToDelete []ResourceActionItem        `json:"upstream_tokens_to_delete"` // 上游即将硬删除的失效/冗余旧令牌
	ChannelsToCreate       []ResourceActionItem        `json:"channels_to_create"`        // 目标站即将新建的渠道
	ChannelsToUpdate       []ResourceActionItem        `json:"channels_to_update"`        // 目标站即将就地更新的渠道
	ChannelsToDelete       []ResourceActionItem        `json:"channels_to_delete"`        // 目标站即将硬删除的旧渠道
	LocalTokenCleanup      *localpg.LegacyTokenSummary `json:"local_token_cleanup"`       // 目标库跨用户旧令牌硬删除与用户归位统计
	PriceWarnings          []string                    `json:"price_warnings"`            // 价格异常波动或倒挂提示列表
}

// GroupStudioItem 前端「分组与加价工作台」合并展示视图项。
type GroupStudioItem struct {
	GroupName          string   `json:"group_name"`           // 分组名
	Enabled            bool     `json:"enabled"`              // 是否启用同步
	HasModels          bool     `json:"has_models"`           // 上游当前是否含有可用模型
	UpstreamDesc       string   `json:"upstream_desc"`        // 上游原始分组说明
	CustomDescription  string   `json:"custom_description"`   // 自定义分组说明覆盖
	PricingMode        string   `json:"pricing_mode"`         // inherit | multiplier | fixed
	CustomMultiplier   float64  `json:"custom_multiplier"`    // 独立乘数
	FixedRatio         float64  `json:"fixed_ratio"`          // 固定倍率
	UpstreamRatio      float64  `json:"upstream_ratio"`       // 上游原始倍率
	EffectiveRatio     float64  `json:"effective_ratio"`      // 实时试算后的生效倍率
	ProfitMarginPct    float64  `json:"profit_margin_pct"`    // 相对上游原价的加价毛利百分比
	InvertedWarning    bool     `json:"inverted_warning"`     // 是否存在倍率低于上游倍率的倒挂风险
	ModelCount         int      `json:"model_count"`          // 分组内有效模型数
	Models             []string `json:"models"`               // 分组内模型名称清单
	InAutoGroups       bool     `json:"in_auto_groups"`       // 是否加入 AutoGroups
	AutoGroupPriority  int      `json:"auto_group_priority"`  // AutoGroups 排序权重
	ModelBlacklistGlob string   `json:"model_blacklist_glob"` // 模型黑名单通配规则
	CustomBaseURL      string   `json:"custom_base_url"`      // 单分组独立上游地址覆盖（留空使用全局上游地址）
	UpstreamTokenID    int      `json:"upstream_token_id"`    // 已绑定的上游 Token ID
	UpstreamKeyMasked  string   `json:"upstream_key_masked"`  // 已绑定的上游脱敏密钥
	LocalChannelID     int      `json:"local_channel_id"`     // 已绑定的目标站渠道 ID
}

// Reconciler 核心同步协调引擎实例。
type Reconciler struct {
	db     *gorm.DB
	box    *crypto.Box
	broker *sse.Broker
	runMu  sync.Mutex // 保证同一时刻仅有一个同步或回滚任务在运行
	active bool
	stMu   sync.RWMutex
}

// NewReconciler 创建核心同步协调器实例。
func NewReconciler(db *gorm.DB, box *crypto.Box, broker *sse.Broker) *Reconciler {
	return &Reconciler{
		db:     db,
		box:    box,
		broker: broker,
	}
}

// IsRunning 查询当前是否有同步任务正在执行中。
func (r *Reconciler) IsRunning() bool {
	r.stMu.RLock()
	defer r.stMu.RUnlock()
	return r.active
}

func (r *Reconciler) setRunning(v bool) {
	r.stMu.Lock()
	r.active = v
	r.stMu.Unlock()
}

// ComputeEffectiveRatio 根据全局加价系数与单分组策略计算最终生效分组倍率（保留 4 位小数）。
func ComputeEffectiveRatio(upRatio, globalMul float64, p model.GroupPolicy) float64 {
	if upRatio <= 0 {
		upRatio = 1.0
	}
	if globalMul <= 0 {
		globalMul = 1.0
	}
	var val float64
	switch p.PricingMode {
	case "multiplier":
		m := p.CustomMultiplier
		if m <= 0 {
			m = 1.0
		}
		val = upRatio * m
	case "fixed":
		val = p.FixedRatio
		if val <= 0 {
			val = upRatio
		}
	default:
		val = upRatio * globalMul
	}
	return round4(val)
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

// BuildTunnelFromConn 解密组装目标数据库内置 SSH 隧道连接参数。
func (r *Reconciler) BuildTunnelFromConn(conn model.Connections) localpg.SSHTunnelConfig {
	sshPass, _ := r.box.Decrypt(conn.SSHPasswordEnc)
	sshKey, _ := r.box.Decrypt(conn.SSHPrivateKeyEnc)
	sshPhrase, _ := r.box.Decrypt(conn.SSHPassphraseEnc)
	return localpg.SSHTunnelConfig{
		Enabled:    conn.SSHEnabled,
		Host:       conn.SSHHost,
		Port:       conn.SSHPort,
		User:       conn.SSHUser,
		AuthType:   conn.SSHAuthType,
		Password:   sshPass,
		PrivateKey: sshKey,
		Passphrase: sshPhrase,
	}
}

// buildClients 从数据库读取并解密上下游连接凭据与 SSH 隧道配置。
func (r *Reconciler) buildClients() (*newapi.Client, *newapi.Client, string, localpg.SSHTunnelConfig, model.Connections, model.SystemSettings, error) {
	var conn model.Connections
	if err := r.db.First(&conn, 1).Error; err != nil {
		return nil, nil, "", localpg.SSHTunnelConfig{}, conn, model.SystemSettings{}, fmt.Errorf("读取连接配置失败: %w", err)
	}
	var settings model.SystemSettings
	if err := r.db.First(&settings, 1).Error; err != nil {
		return nil, nil, "", localpg.SSHTunnelConfig{}, conn, settings, fmt.Errorf("读取系统设置失败: %w", err)
	}

	upPass, _ := r.box.Decrypt(conn.UpPasswordEnc)
	upPAT, _ := r.box.Decrypt(conn.UpAccessTokenEnc)
	localPass, _ := r.box.Decrypt(conn.LocalAdminPassEnc)
	localPAT, _ := r.box.Decrypt(conn.LocalPATTokenEnc)
	pgDSN, _ := r.box.Decrypt(conn.LocalPGDSNEnc)
	tunnel := r.BuildTunnelFromConn(conn)

	upClient := newapi.NewClient(newapi.ClientConfig{
		BaseURL:  conn.UpBaseURL,
		Username: conn.UpUsername,
		Password: upPass,
		PATToken: upPAT,
		UserID:   conn.UpUserID,
	})
	localClient := newapi.NewClient(newapi.ClientConfig{
		BaseURL:  conn.LocalBaseURL,
		Username: conn.LocalAdminUser,
		Password: localPass,
		PATToken: localPAT,
		UserID:   conn.LocalUserID,
	})
	return upClient, localClient, pgDSN, tunnel, conn, settings, nil
}

// FetchUpstreamPerfSummary 在线拉取上游全站模型的成功率状态、平均延迟与 TPS 吞吐汇总数据。
func (r *Reconciler) FetchUpstreamPerfSummary(ctx context.Context, hours int) (*newapi.PerfSummaryAllData, error) {
	upClient, _, _, _, _, _, err := r.buildClients()
	if err != nil {
		return nil, err
	}
	if _, err := upClient.EnsureAuth(ctx); err != nil {
		return nil, err
	}
	return upClient.GetPerfMetricsSummary(ctx, hours)
}

// DiscoverUpstream 在线拉取上游最新定价与分组清单，自动将新发现分组入库合并，并返回前端工作台视图。
func (r *Reconciler) DiscoverUpstream(ctx context.Context) ([]GroupStudioItem, *newapi.PricingResponse, *newapi.UserProfile, error) {
	upClient, _, _, _, conn, settings, err := r.buildClients()
	if err != nil {
		return nil, nil, nil, err
	}
	prof, err := upClient.EnsureAuth(ctx)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("上游登录鉴权失败: %w", err)
	}
	if prof.ID > 0 && prof.ID != conn.UpUserID {
		r.db.Model(&model.Connections{}).Where("id = 1").Update("up_user_id", prof.ID)
	}

	pricing, err := upClient.GetPricing(ctx)
	if err != nil {
		return nil, nil, prof, err
	}

	groupModels := extractModelsByUsableGroup(pricing)

	var existingPolicies []model.GroupPolicy
	r.db.Find(&existingPolicies)
	policyMap := make(map[string]model.GroupPolicy, len(existingPolicies))
	for _, p := range existingPolicies {
		policyMap[p.GroupName] = p
	}

	var bindings []model.ResourceBinding
	r.db.Find(&bindings)
	bindMap := make(map[string]model.ResourceBinding, len(bindings))
	for _, b := range bindings {
		bindMap[b.GroupName] = b
	}

	autoSet := make(map[string]int)
	for idx, g := range pricing.AutoGroups {
		autoSet[g] = (idx + 1) * 10
	}

	groupNames := make([]string, 0, len(pricing.UsableGroup))
	for g := range pricing.UsableGroup {
		groupNames = append(groupNames, g)
	}
	sort.Strings(groupNames)

	items := make([]GroupStudioItem, 0, len(groupNames))
	for _, g := range groupNames {
		desc := pricing.UsableGroup[g]
		upRatio, ok := pricing.GroupRatio[g]
		if !ok || upRatio <= 0 {
			upRatio = 1.0
		}
		rawModels := groupModels[g]
		pol, exists := policyMap[g]
		if !exists {
			prio, inAuto := autoSet[g]
			if !inAuto {
				prio = 100
			}
			pol = model.GroupPolicy{
				GroupName:         g,
				Enabled:           true,
				PricingMode:       "inherit",
				CustomMultiplier:  settings.GlobalGroupMultiplier,
				FixedRatio:        upRatio,
				UpstreamDesc:      desc,
				InAutoGroups:      inAuto,
				AutoGroupPriority: prio,
			}
		} else {
			pol.UpstreamDesc = desc
		}

		filteredModels := filterModelsByGlob(rawModels, pol.ModelBlacklistGlob)
		effRatio := ComputeEffectiveRatio(upRatio, settings.GlobalGroupMultiplier, pol)
		modelsBytes, _ := json.Marshal(filteredModels)
		pol.LastUpstreamRatio = upRatio
		pol.LastEffectiveRatio = effRatio
		pol.LastModelCount = len(filteredModels)
		pol.ModelsJSON = string(modelsBytes)

		r.db.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "group_name"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"upstream_desc", "last_upstream_ratio", "last_effective_ratio", "last_model_count", "models_json", "updated_at",
			}),
		}).Create(&pol)

		margin := 0.0
		if upRatio > 0 {
			margin = math.Round(((effRatio-upRatio)/upRatio)*10000) / 100
		}
		bind := bindMap[g]
		items = append(items, GroupStudioItem{
			GroupName:          g,
			Enabled:            pol.Enabled,
			HasModels:          len(filteredModels) > 0,
			UpstreamDesc:       desc,
			CustomDescription:  pol.CustomDescription,
			PricingMode:        pol.PricingMode,
			CustomMultiplier:   pol.CustomMultiplier,
			FixedRatio:         pol.FixedRatio,
			UpstreamRatio:      upRatio,
			EffectiveRatio:     effRatio,
			ProfitMarginPct:    margin,
			InvertedWarning:    effRatio+1e-9 < upRatio,
			ModelCount:         len(filteredModels),
			Models:             filteredModels,
			InAutoGroups:       pol.InAutoGroups,
			AutoGroupPriority:  pol.AutoGroupPriority,
			ModelBlacklistGlob: pol.ModelBlacklistGlob,
			CustomBaseURL:      pol.CustomBaseURL,
			UpstreamTokenID:    bind.UpstreamTokenID,
			UpstreamKeyMasked:  bind.UpstreamKeyMasked,
			LocalChannelID:     bind.LocalChannelID,
		})
	}

	sort.SliceStable(items, func(i, j int) bool {
		if items[i].HasModels != items[j].HasModels {
			return items[i].HasModels
		}
		return items[i].GroupName < items[j].GroupName
	})
	return items, pricing, prof, nil
}

// syncPerfMetricsToTarget 并发拉取上游各模型的逐小时健康状态、TTFT、总延迟与 TPS 曲线，并幂等写入目标站 perf_metrics 表。
func (r *Reconciler) syncPerfMetricsToTarget(
	ctx context.Context,
	upClient *newapi.Client,
	pgDSN string,
	tunnel localpg.SSHTunnelConfig,
	pricing *newapi.PricingResponse,
	activeGroupSet map[string]bool,
	settings model.SystemSettings,
) (int, error) {
	if strings.TrimSpace(pgDSN) == "" {
		return 0, errors.New("未配置目标 PostgreSQL 连接串，跳过 perf_metrics 回写")
	}
	hours := settings.PerfSyncHours
	if hours <= 0 {
		hours = 24
	}
	if hours > 168 {
		hours = 168
	}

	// 收集需要同步性能指标的去重模型及其有效分组列表
	type modelJob struct {
		name   string
		groups []string
	}
	jobs := make([]modelJob, 0, len(pricing.Data))
	for _, m := range pricing.Data {
		name := strings.TrimSpace(m.ModelName)
		if name == "" {
			continue
		}
		var gs []string
		for _, g := range m.EnableGroups {
			if len(activeGroupSet) == 0 || activeGroupSet[g] {
				gs = append(gs, g)
			}
		}
		if len(gs) > 0 {
			jobs = append(jobs, modelJob{name: name, groups: gs})
		}
	}
	if len(jobs) == 0 {
		return 0, nil
	}

	// 使用 6 路有界并发拉取上游单模型分时性能明细，兼顾速度与上游友好度
	jobCh := make(chan modelJob, len(jobs))
	for _, j := range jobs {
		jobCh <- j
	}
	close(jobCh)

	var rowsMu sync.Mutex
	var allRows []localpg.PerfBucketRow
	var wg sync.WaitGroup

	workerCount := 6
	if len(jobs) < workerCount {
		workerCount = len(jobs)
	}
	for w := 0; w < workerCount; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobCh {
				if ctx.Err() != nil {
					return
				}
				detail, err := upClient.GetModelPerfMetrics(ctx, job.name, hours)
				if err != nil || detail == nil {
					continue
				}
				var localRows []localpg.PerfBucketRow
				if len(detail.Groups) > 0 {
					for _, grp := range detail.Groups {
						if len(activeGroupSet) > 0 && !activeGroupSet[grp.Group] {
							continue
						}
						for _, pt := range grp.Series {
							if pt.Ts <= 0 {
								continue
							}
							localRows = append(localRows, localpg.BuildPerfBucketRow(
								job.name, grp.Group, pt.Ts,
								pt.AvgTtftMs, pt.AvgLatencyMs, pt.SuccessRate, pt.AvgTps,
								settings.PerfRTTOffsetMs,
							))
						}
					}
				} else if len(detail.Series) > 0 {
					// 若上游隐藏了按分组拆分，则将聚合曲线同步至该模型所属的有效分组
					for _, gName := range job.groups {
						for _, pt := range detail.Series {
							if pt.Ts <= 0 {
								continue
							}
							localRows = append(localRows, localpg.BuildPerfBucketRow(
								job.name, gName, pt.Ts,
								pt.AvgTtftMs, pt.AvgLatencyMs, pt.SuccessRate, pt.AvgTps,
								settings.PerfRTTOffsetMs,
							))
						}
					}
				}
				if len(localRows) > 0 {
					rowsMu.Lock()
					allRows = append(allRows, localRows...)
					rowsMu.Unlock()
				}
			}
		}()
	}
	wg.Wait()

	if len(allRows) == 0 {
		return 0, nil
	}
	return localpg.UpsertPerfMetrics(ctx, pgDSN, tunnel, allRows, settings.PerfSyncMode)
}

// RunPerfSyncOnly 独立执行一次快速的上游模型健康状态、TTFT、延迟与吞吐指标同步（无需修改渠道或令牌，即使尚未配置目标 Admin 密码也可通过 PG/SSH 隧道独立运行）。
func (r *Reconciler) RunPerfSyncOnly(ctx context.Context) (*model.SyncRun, error) {
	if !r.runMu.TryLock() {
		return nil, errors.New("当前已有同步任务正在运行，请稍候再试")
	}
	defer r.runMu.Unlock()
	r.setRunning(true)
	defer r.setRunning(false)

	start := time.Now()
	runRec := &model.SyncRun{
		TriggerSource: "perf_only",
		Status:        "running",
		CreatedAt:     start,
	}
	r.db.Create(runRec)

	upClient, _, pgDSN, tunnel, _, settings, err := r.buildClients()
	if err != nil {
		runRec.Status = "failed"
		runRec.ErrorMessage = err.Error()
		r.db.Save(runRec)
		return runRec, err
	}

	r.broker.Publish("INFO", "PERF-SYNC", "开始独立拉取上游 %dh 模型状态、首字延迟 (TTFT)、总延迟与吞吐 (TPS) 指标...", settings.PerfSyncHours)
	prof, err := upClient.EnsureAuth(ctx)
	if err != nil {
		runRec.Status = "failed"
		runRec.ErrorMessage = err.Error()
		r.db.Save(runRec)
		r.broker.Publish("ERROR", "PERF-SYNC", "上游鉴权失败: %v", err)
		return runRec, err
	}
	runRec.UpstreamBalanceUSD = prof.BalanceUSD

	studioItems, pricing, _, err := r.DiscoverUpstream(ctx)
	if err != nil {
		runRec.Status = "failed"
		runRec.ErrorMessage = err.Error()
		r.db.Save(runRec)
		r.broker.Publish("ERROR", "PERF-SYNC", "拉取上游模型清单失败: %v", err)
		return runRec, err
	}

	activeSet := make(map[string]bool)
	for _, it := range studioItems {
		if it.Enabled && it.HasModels {
			activeSet[it.GroupName] = true
		}
	}

	affected, err := r.syncPerfMetricsToTarget(ctx, upClient, pgDSN, tunnel, pricing, activeSet, settings)
	if err != nil {
		runRec.Status = "failed"
		runRec.ErrorMessage = err.Error()
		runRec.DurationMs = time.Since(start).Milliseconds()
		r.db.Save(runRec)
		r.broker.Publish("ERROR", "PERF-SYNC", "回写目标库 perf_metrics 失败: %v", err)
		return runRec, err
	}

	runRec.Status = "success"
	runRec.SyncedGroups = len(activeSet)
	runRec.SyncedModels = len(pricing.Data)
	runRec.SyncedPerfBuckets = affected
	runRec.DurationMs = time.Since(start).Milliseconds()
	r.db.Save(runRec)

	tunnelNote := "内网直连"
	if tunnel.Enabled {
		tunnelNote = "经由 SSH 加密隧道"
	}
	r.broker.Publish("SUCCESS", "DONE", "模型健康与性能指标同步完成 (%s, 模式=%s, 耗时 %dms)：成功写入/更新 %d 条分时状态桶",
		tunnelNote, settings.PerfSyncMode, runRec.DurationMs, affected)
	return runRec, nil
}

// RunSync 执行完整的七阶段声明式同步（或 Dry-Run 差异预演），全程并发互斥保护。
func (r *Reconciler) RunSync(ctx context.Context, opts SyncOptions) (*model.SyncRun, *DiffReport, error) {
	if !r.runMu.TryLock() {
		return nil, nil, errors.New("当前已有同步或回滚任务正在运行，请稍候再试")
	}
	defer r.runMu.Unlock()
	r.setRunning(true)
	defer r.setRunning(false)

	start := time.Now()
	trigger := opts.TriggerSource
	if opts.DryRun {
		trigger = "dry_run"
	} else if trigger == "" {
		trigger = "manual"
	}

	runRec := &model.SyncRun{
		TriggerSource: trigger,
		Status:        "running",
		CreatedAt:     start,
	}
	r.db.Create(runRec)

	modeLabel := "正式同步"
	if opts.DryRun {
		modeLabel = "预演模式 (Dry-Run)"
	}
	r.broker.Publish("INFO", "INIT", "开始执行 [%s]，触发源: %s", modeLabel, trigger)

	var webhookURLCached string
	triggerLabel := "手动触发"
	if trigger == "cron" {
		triggerLabel = "定时自动同步"
	} else if trigger == "dry_run" {
		triggerLabel = "预演模式 (Dry-Run)"
	}

	failRun := func(status string, err error) (*model.SyncRun, *DiffReport, error) {
		runRec.Status = status
		runRec.ErrorMessage = err.Error()
		runRec.DurationMs = time.Since(start).Milliseconds()
		r.db.Save(runRec)
		r.broker.Publish("ERROR", "ABORT", "任务中止 (%s): %v", status, err)

		// 正式同步发生非熔断异常失败时，自动推送红色失败告警卡片（熔断场景已有专属卡片，不重复发送）
		if !opts.DryRun && status == "failed" && webhookURLCached != "" {
			_ = notify.SendMessage(ctx, webhookURLCached, notify.Message{
				Level:    notify.LevelError,
				Title:    "NewAPI-Sync-Hub 同步执行失败",
				Subtitle: fmt.Sprintf("触发源：%s · 耗时 %.2f 秒", triggerLabel, float64(runRec.DurationMs)/1000.0),
				Fields: []notify.Field{
					{Label: "🛑 运行状态", Value: "执行失败 (failed)"},
					{Label: "💰 上游余额", Value: fmt.Sprintf("$%.2f", runRec.UpstreamBalanceUSD)},
				},
				Details: []string{
					fmt.Sprintf("失败原因：%s", err.Error()),
					"本次同步已中止，请登录 NewAPI-Sync-Hub 控制台查看实时日志或回滚快照。",
				},
			})
		}
		return runRec, nil, err
	}

	upClient, localClient, pgDSN, tunnel, _, settings, err := r.buildClients()
	if err != nil {
		return failRun("failed", err)
	}
	webhookURLCached = settings.WebhookURL

	// ==================== 阶段 1：上下游鉴权、数据采集与熔断校验 ====================
	r.broker.Publish("INFO", "PHASE-1", "正在连接上游进行鉴权并拉取定价、令牌与健康摘要...")
	upProf, err := upClient.EnsureAuth(ctx)
	if err != nil {
		return failRun("failed", fmt.Errorf("上游鉴权失败: %w", err))
	}
	runRec.UpstreamBalanceUSD = upProf.BalanceUSD
	r.broker.Publish("INFO", "PHASE-1", "上游登录成功：用户 [%s] (ID=%d)，当前剩余额度 $%.2f", upProf.Username, upProf.ID, upProf.BalanceUSD)
	if settings.UpstreamBalanceWarnUSD > 0 && upProf.BalanceUSD < settings.UpstreamBalanceWarnUSD {
		r.broker.Publish("WARN", "BALANCE", "上游账户余额 ($%.2f) 低于预警阈值 ($%.2f)，请及时充值！", upProf.BalanceUSD, settings.UpstreamBalanceWarnUSD)
	}

	studioItems, pricing, _, err := r.DiscoverUpstream(ctx)
	if err != nil {
		return failRun("failed", fmt.Errorf("拉取上游定价失败: %w", err))
	}
	if len(pricing.Data) < settings.MinModelsCircuitBreaker {
		guardErr := fmt.Errorf("触发防误删熔断护栏：上游返回模型数 (%d) 低于最小安全阈值 (%d)", len(pricing.Data), settings.MinModelsCircuitBreaker)
		if !opts.DryRun && settings.WebhookURL != "" {
			_ = notify.SendMessage(ctx, settings.WebhookURL, notify.Message{
				Level:    notify.LevelError,
				Title:    "NewAPI-Sync-Hub 防误删熔断告警",
				Subtitle: fmt.Sprintf("触发源：%s · 已自动中止本次同步，未执行任何写入或删除", triggerLabel),
				Fields: []notify.Field{
					{Label: "📉 上游返回模型数", Value: fmt.Sprintf("%d 个", len(pricing.Data))},
					{Label: "🛡️ 最小熔断阈值", Value: fmt.Sprintf("%d 个", settings.MinModelsCircuitBreaker)},
					{Label: "💰 上游剩余余额", Value: fmt.Sprintf("$%.2f", runRec.UpstreamBalanceUSD)},
					{Label: "🔒 目标站状态", Value: "已保护（零变更）"},
				},
				Details: []string{
					guardErr.Error(),
					"请检查上游站点是否出现故障或模型清单异常清空。",
				},
			})
		}
		return failRun("aborted_by_guard", guardErr)
	}

	upTokens, err := upClient.ListAllTokens(ctx)
	if err != nil {
		return failRun("failed", fmt.Errorf("读取上游令牌列表失败: %w", err))
	}

	var perfGlobal *newapi.PerfAggregate
	if settings.SyncPerfMetrics {
		if pSum, perr := upClient.GetPerfMetricsSummary(ctx, settings.PerfSyncHours); perr == nil && pSum != nil {
			perfGlobal = pSum.Summary
		}
	}

	r.broker.Publish("INFO", "PHASE-1", "正在验证目标站 New API 管理员权限与读取当前状态...")
	if _, err := localClient.EnsureAuth(ctx); err != nil {
		return failRun("failed", fmt.Errorf("目标站 New API 管理员鉴权失败（请在系统设置中检查管理员密码或 PAT 令牌）: %w", err))
	}
	localOpts, err := localClient.GetOptions(ctx)
	if err != nil {
		return failRun("failed", fmt.Errorf("读取目标站系统 Options 失败: %w", err))
	}
	localChannels, err := localClient.ListAllChannels(ctx)
	if err != nil {
		return failRun("failed", fmt.Errorf("读取目标站渠道列表失败: %w", err))
	}

	// ==================== 阶段 2：计算目标状态与完整差异报表 ====================
	activeItems := make([]GroupStudioItem, 0)
	activeGroupSet := make(map[string]GroupStudioItem)
	activeGroupBool := make(map[string]bool)
	activeGroupNames := make([]string, 0)
	for _, it := range studioItems {
		if it.Enabled && it.HasModels {
			activeItems = append(activeItems, it)
			activeGroupSet[it.GroupName] = it
			activeGroupBool[it.GroupName] = true
			activeGroupNames = append(activeGroupNames, it.GroupName)
		}
	}
	if len(activeItems) == 0 {
		guardErr := errors.New("触发防误删熔断护栏：筛选后有效分组数为 0，拒绝清空目标站分组与渠道")
		if !opts.DryRun && settings.WebhookURL != "" {
			_ = notify.SendMessage(ctx, settings.WebhookURL, notify.Message{
				Level:    notify.LevelError,
				Title:    "NewAPI-Sync-Hub 防误删熔断告警",
				Subtitle: fmt.Sprintf("触发源：%s · 已自动中止本次同步，未执行任何写入或删除", triggerLabel),
				Fields: []notify.Field{
					{Label: "📦 有效分组数", Value: "0 组"},
					{Label: "💰 上游剩余余额", Value: fmt.Sprintf("$%.2f", runRec.UpstreamBalanceUSD)},
					{Label: "🔒 目标站状态", Value: "已保护（零变更）"},
				},
				Details: []string{
					guardErr.Error(),
					"请检查上游分组列表或本地分组启用策略是否被全部关闭。",
				},
			})
		}
		return failRun("aborted_by_guard", guardErr)
	}

	oldGroupRatios := make(map[string]float64)
	_ = json.Unmarshal([]byte(localOpts["GroupRatio"]), &oldGroupRatios)
	oldUsableGroups := make(map[string]string)
	_ = json.Unmarshal([]byte(localOpts["UserUsableGroups"]), &oldUsableGroups)

	report := &DiffReport{
		UpstreamUser:       upProf.Username,
		UpstreamBalanceUSD: upProf.BalanceUSD,
		ActiveGroupCount:   len(activeItems),
		TotalModelCount:    len(pricing.Data),
		PerfSyncEnabled:    settings.SyncPerfMetrics,
		PerfSyncMode:       settings.PerfSyncMode,
		PerfGlobalSummary:  perfGlobal,
	}

	for oldG := range oldGroupRatios {
		if _, ok := activeGroupSet[oldG]; !ok {
			report.RemovedLocalGroups = append(report.RemovedLocalGroups, oldG)
		}
	}
	for oldG := range oldUsableGroups {
		if _, ok := activeGroupSet[oldG]; !ok && !containsStr(report.RemovedLocalGroups, oldG) {
			report.RemovedLocalGroups = append(report.RemovedLocalGroups, oldG)
		}
	}
	sort.Strings(report.RemovedLocalGroups)

	targetGroupRatio := make(map[string]float64, len(activeItems))
	targetUsableGroups := make(map[string]string, len(activeItems))
	type autoCand struct {
		name string
		prio int
	}
	var autoCands []autoCand

	for _, it := range activeItems {
		desc := strings.TrimSpace(it.CustomDescription)
		if desc == "" {
			desc = it.UpstreamDesc
		}
		if desc == "" {
			desc = it.GroupName
		}
		targetGroupRatio[it.GroupName] = it.EffectiveRatio
		targetUsableGroups[it.GroupName] = desc
		if it.InAutoGroups {
			autoCands = append(autoCands, autoCand{name: it.GroupName, prio: it.AutoGroupPriority})
		}
		if it.InvertedWarning {
			report.PriceWarnings = append(report.PriceWarnings, fmt.Sprintf("分组 [%s] 生效倍率 (%.4f) 低于上游原倍率 (%.4f)，存在亏本倒挂风险", it.GroupName, it.EffectiveRatio, it.UpstreamRatio))
		}

		oldVal, existed := oldGroupRatios[it.GroupName]
		action := "unchanged"
		if !existed {
			action = "add"
		} else if math.Abs(oldVal-it.EffectiveRatio) > 1e-6 {
			action = "update"
		}
		report.GroupDiffs = append(report.GroupDiffs, GroupRatioDiff{
			GroupName:     it.GroupName,
			Description:   desc,
			UpstreamRatio: it.UpstreamRatio,
			OldLocalRatio: oldVal,
			NewLocalRatio: it.EffectiveRatio,
			PricingMode:   it.PricingMode,
			ModelCount:    it.ModelCount,
			Action:        action,
		})
	}

	sort.Slice(autoCands, func(i, j int) bool {
		if autoCands[i].prio != autoCands[j].prio {
			return autoCands[i].prio < autoCands[j].prio
		}
		return autoCands[i].name < autoCands[j].name
	})
	targetAutoGroups := make([]string, 0, len(autoCands))
	for _, c := range autoCands {
		targetAutoGroups = append(targetAutoGroups, c.name)
	}

	modelMul := settings.GlobalModelMultiplier
	if modelMul <= 0 {
		modelMul = 1.0
	}
	oldModelRatio := make(map[string]float64)
	_ = json.Unmarshal([]byte(localOpts["ModelRatio"]), &oldModelRatio)

	targetModelRatio := make(map[string]float64)
	targetCompletionRatio := make(map[string]float64)
	targetModelPrice := make(map[string]float64)
	targetCacheRatio := make(map[string]float64)

	for _, m := range pricing.Data {
		name := strings.TrimSpace(m.ModelName)
		if name == "" {
			continue
		}
		if m.QuotaType == 1 {
			price := round4(m.ModelPrice * modelMul)
			targetModelPrice[name] = price
			if price <= 0 {
				report.PriceWarnings = append(report.PriceWarnings, fmt.Sprintf("按次模型 [%s] 上游价格为 0", name))
			}
		} else {
			mr := round4(m.ModelRatio * modelMul)
			targetModelRatio[name] = mr
			if m.CompletionRatio > 0 {
				targetCompletionRatio[name] = round4(m.CompletionRatio)
			}
			if mr <= 0 {
				report.PriceWarnings = append(report.PriceWarnings, fmt.Sprintf("按量模型 [%s] 上游输入倍率为 0", name))
			} else if oldR, ok := oldModelRatio[name]; ok && oldR > 0 && settings.MaxPriceSpikeRatio > 1 && (mr/oldR) >= settings.MaxPriceSpikeRatio {
				report.PriceWarnings = append(report.PriceWarnings, fmt.Sprintf("模型 [%s] 倍率涨幅达 %.1f 倍 (%.4f -> %.4f)", name, mr/oldR, oldR, mr))
			}
		}
		if m.CacheRatio != nil && *m.CacheRatio >= 0 {
			targetCacheRatio[name] = round4(*m.CacheRatio)
		}
	}

	var savedBindings []model.ResourceBinding
	r.db.Find(&savedBindings)
	bindByGroup := make(map[string]model.ResourceBinding, len(savedBindings))
	for _, b := range savedBindings {
		bindByGroup[b.GroupName] = b
	}

	chosenUpToken := make(map[string]newapi.TokenItem)
	for _, tok := range upTokens {
		_, isActive := activeGroupSet[tok.Group]
		isUsableTok := tok.Status == 1 && tok.UnlimitedQuota && (tok.ExpiredTime == -1 || tok.ExpiredTime > time.Now().Unix()+86400)
		if !isActive || !isUsableTok {
			if settings.PurgeUpstreamOldTokens {
				reason := "所属分组已下线或无可用模型"
				if isActive && !isUsableTok {
					reason = "令牌已禁用、已过期或非无限额度"
				}
				report.UpstreamTokensToDelete = append(report.UpstreamTokensToDelete, ResourceActionItem{
					ID: tok.ID, Name: tok.Name, Group: tok.Group, Reason: reason,
				})
			}
			continue
		}
		prev, alreadyChosen := chosenUpToken[tok.Group]
		if !alreadyChosen {
			chosenUpToken[tok.Group] = tok
		} else {
			boundID := bindByGroup[tok.Group].UpstreamTokenID
			if tok.ID == boundID && prev.ID != boundID {
				chosenUpToken[tok.Group] = tok
				if settings.PurgeUpstreamOldTokens {
					report.UpstreamTokensToDelete = append(report.UpstreamTokensToDelete, ResourceActionItem{
						ID: prev.ID, Name: prev.Name, Group: prev.Group, Reason: "同一分组重复冗余令牌",
					})
				}
			} else if settings.PurgeUpstreamOldTokens {
				report.UpstreamTokensToDelete = append(report.UpstreamTokensToDelete, ResourceActionItem{
					ID: tok.ID, Name: tok.Name, Group: tok.Group, Reason: "同一分组重复冗余令牌",
				})
			}
		}
	}

	for _, it := range activeItems {
		if tok, ok := chosenUpToken[it.GroupName]; ok {
			report.UpstreamTokensReused = append(report.UpstreamTokensReused, ResourceActionItem{
				ID: tok.ID, Name: tok.Name, Group: it.GroupName, Reason: "复用已有无限额令牌",
			})
		} else {
			report.UpstreamTokensToCreate = append(report.UpstreamTokensToCreate, ResourceActionItem{
				Name: "sync-" + it.GroupName, Group: it.GroupName, Reason: "活跃分组缺少有效令牌，自动补建",
			})
		}
	}

	protectedIDs := parseProtectedIDs(settings.ProtectedChannelIDsJSON)
	matchedChannelByGroup := make(map[string]newapi.ChannelItem)
	usedChannelIDs := make(map[int]bool)

	upHostNorm := normalizeURL(upClientBaseURL(r, upClient))
	for _, it := range activeItems {
		expectedName := formatChannelName(settings.ChannelNameTemplate, it.GroupName)
		boundChID := bindByGroup[it.GroupName].LocalChannelID
		customHostNorm := normalizeURL(it.CustomBaseURL)
		for _, ch := range localChannels {
			if usedChannelIDs[ch.ID] {
				continue
			}
			if boundChID > 0 && ch.ID == boundChID {
				matchedChannelByGroup[it.GroupName] = ch
				usedChannelIDs[ch.ID] = true
				break
			}
			chBaseNorm := normalizeURL(ch.BaseURL)
			if (ch.Tag == ManagedChannelTag || chBaseNorm == upHostNorm || (customHostNorm != "" && chBaseNorm == customHostNorm)) &&
				(ch.Group == it.GroupName || ch.Name == expectedName) {
				matchedChannelByGroup[it.GroupName] = ch
				usedChannelIDs[ch.ID] = true
				break
			}
		}
		extraRoute := ""
		if strings.TrimSpace(it.CustomBaseURL) != "" {
			extraRoute = fmt.Sprintf(" [独立上游: %s]", strings.TrimRight(strings.TrimSpace(it.CustomBaseURL), "/"))
		}
		if ch, ok := matchedChannelByGroup[it.GroupName]; ok {
			report.ChannelsToUpdate = append(report.ChannelsToUpdate, ResourceActionItem{
				ID: ch.ID, Name: expectedName, Group: it.GroupName, Reason: fmt.Sprintf("就地对齐 %d 个模型与分组专属密钥%s", it.ModelCount, extraRoute),
			})
		} else {
			report.ChannelsToCreate = append(report.ChannelsToCreate, ResourceActionItem{
				Name: expectedName, Group: it.GroupName, Reason: fmt.Sprintf("新建 type=60 多协议聚合渠道 (%d 个模型)%s", it.ModelCount, extraRoute),
			})
		}
	}

	if settings.PurgeLocalOldChannels {
		for _, ch := range localChannels {
			if usedChannelIDs[ch.ID] || protectedIDs[ch.ID] {
				continue
			}
			report.ChannelsToDelete = append(report.ChannelsToDelete, ResourceActionItem{
				ID: ch.ID, Name: ch.Name, Group: ch.Group, Reason: "非当前活跃上游分组渠道（硬删除清理）",
			})
		}
	}

	if settings.PurgeLocalInvalidTokens || opts.PurgeAllLegacyTokens {
		cleanStat, cerr := localpg.InspectCleanup(ctx, pgDSN, tunnel, activeGroupNames, opts.PurgeAllLegacyTokens)
		if cerr != nil {
			r.broker.Publish("WARN", "PG-CHECK", "预览目标 PostgreSQL 旧令牌统计提示: %v", cerr)
		} else {
			report.LocalTokenCleanup = cleanStat
		}
	}

	reportBytes, _ := json.Marshal(report)
	runRec.DiffReportJSON = string(reportBytes)
	runRec.SyncedGroups = len(activeItems)
	runRec.SyncedModels = len(pricing.Data)

	if opts.DryRun {
		runRec.Status = "success"
		runRec.DurationMs = time.Since(start).Milliseconds()
		r.db.Save(runRec)
		r.broker.Publish("SUCCESS", "DRY-RUN", "预演计算完成：活跃分组 %d 个，待补建上游令牌 %d 个，待删上游旧令牌 %d 个，待删目标站旧渠道 %d 条",
			len(activeItems), len(report.UpstreamTokensToCreate), len(report.UpstreamTokensToDelete), len(report.ChannelsToDelete))
		return runRec, report, nil
	}

	// ==================== 阶段 3：创建变更前本地回滚快照 ====================
	r.broker.Publish("INFO", "PHASE-3", "正在导出目标站覆盖前 Options 与渠道备份快照...")
	backupOpts := map[string]string{
		"GroupRatio":       localOpts["GroupRatio"],
		"UserUsableGroups": localOpts["UserUsableGroups"],
		"AutoGroups":       localOpts["AutoGroups"],
		"ModelRatio":       localOpts["ModelRatio"],
		"CompletionRatio":  localOpts["CompletionRatio"],
		"ModelPrice":       localOpts["ModelPrice"],
		"CacheRatio":       localOpts["CacheRatio"],
	}
	bOptsJSON, _ := json.Marshal(backupOpts)
	bChsJSON, _ := json.Marshal(localChannels)
	snap := &model.Snapshot{
		SyncRunID:         runRec.ID,
		Note:              fmt.Sprintf("同步 #%d 前自动备份 (%s)", runRec.ID, trigger),
		LocalOptionsJSON:  string(bOptsJSON),
		LocalChannelsJSON: string(bChsJSON),
	}
	r.db.Create(snap)
	runRec.SnapshotID = snap.ID
	r.pruneOldSnapshots(10)

	// ==================== 阶段 4：上游令牌自动补建、明文提取与旧令牌硬删除 ====================
	r.broker.Publish("INFO", "PHASE-4", "正在协调上游 API 令牌（复用 %d，新建 %d，硬删除 %d）...",
		len(report.UpstreamTokensReused), len(report.UpstreamTokensToCreate), len(report.UpstreamTokensToDelete))

	if len(report.UpstreamTokensToCreate) > 0 {
		for _, item := range report.UpstreamTokensToCreate {
			if err := upClient.CreateGroupToken(ctx, item.Name, item.Group); err != nil {
				return failRun("failed", err)
			}
			runRec.AddedUpTokens++
			r.broker.Publish("INFO", "UP-TOKEN", "已在上游为分组 [%s] 创建无限额令牌 [%s]", item.Group, item.Name)
		}
		refreshedTokens, err := upClient.ListAllTokens(ctx)
		if err != nil {
			return failRun("failed", fmt.Errorf("刷新上游令牌列表失败: %w", err))
		}
		for _, tok := range refreshedTokens {
			if _, ok := activeGroupSet[tok.Group]; ok && tok.Status == 1 && tok.UnlimitedQuota {
				if _, exists := chosenUpToken[tok.Group]; !exists {
					chosenUpToken[tok.Group] = tok
				}
			}
		}
	}
	runRec.ReusedUpTokens = len(report.UpstreamTokensReused)

	plainKeyByGroup := make(map[string]string, len(activeItems))
	for _, it := range activeItems {
		tok, ok := chosenUpToken[it.GroupName]
		if !ok {
			return failRun("failed", fmt.Errorf("未能定位上游分组 [%s] 的有效令牌", it.GroupName))
		}
		cachedBind := bindByGroup[it.GroupName]
		var plainKey string
		if cachedBind.UpstreamTokenID == tok.ID && cachedBind.UpstreamKeyEnc != "" {
			plainKey, _ = r.box.Decrypt(cachedBind.UpstreamKeyEnc)
		}
		if plainKey == "" {
			k, err := upClient.FetchTokenPlainKey(ctx, tok.ID)
			if err != nil {
				return failRun("failed", fmt.Errorf("提取上游分组 [%s] (Token #%d) 明文密钥失败: %w", it.GroupName, tok.ID, err))
			}
			plainKey = k
		}
		plainKeyByGroup[it.GroupName] = plainKey
	}

	if settings.PurgeUpstreamOldTokens && len(report.UpstreamTokensToDelete) > 0 {
		for _, del := range report.UpstreamTokensToDelete {
			if err := upClient.DeleteToken(ctx, del.ID); err != nil {
				r.broker.Publish("WARN", "UP-TOKEN", "删除上游旧令牌 #%d (%s / %s) 失败: %v", del.ID, del.Name, del.Group, err)
			} else {
				runRec.DeletedUpTokens++
				r.broker.Publish("INFO", "UP-TOKEN", "已硬删除上游旧令牌 #%d [分组=%s, 原因=%s]", del.ID, del.Group, del.Reason)
			}
		}
	}

	// ==================== 阶段 5：目标站渠道差量对齐更新与非托管旧渠道硬删除 ====================
	r.broker.Publish("INFO", "PHASE-5", "正在差量比对并同步目标站 type=60 多协议渠道（跳过无变更渠道以减轻目标站缓存重建压力）...")
	upBaseClean := strings.TrimRight(upClientBaseURL(r, upClient), "/")
	skippedUnchangedChannels := 0
	channelMutations := 0

	for _, it := range activeItems {
		chName := formatChannelName(settings.ChannelNameTemplate, it.GroupName)
		modelsCSV := strings.Join(it.Models, ",")
		plainKey := plainKeyByGroup[it.GroupName]
		tok := chosenUpToken[it.GroupName]
		// 若该分组配置了独立上游地址（如生图直连域名），则优先使用独立地址覆盖全局上游地址
		targetBaseURL := upBaseClean
		if custom := strings.TrimRight(strings.TrimSpace(it.CustomBaseURL), "/"); custom != "" {
			targetBaseURL = custom
		}

		if existingCh, ok := matchedChannelByGroup[it.GroupName]; ok {
			// 比对现有渠道全部关键属性与绑定令牌，若完全一致且处于启用状态则跳过 PUT 写入，避免触发 New API 高频 InitChannelCache 竞态
			if !channelNeedsUpdate(existingCh, chName, targetBaseURL, modelsCSV, it.GroupName, bindByGroup[it.GroupName], tok.ID, plainKey) {
				skippedUnchangedChannels++
				continue
			}
			// 连续变更多个渠道时增加 150ms 平缓间隔，错开 New API 异步重建渠道缓存窗口
			if channelMutations > 0 {
				time.Sleep(150 * time.Millisecond)
			}
			upd := newapi.ChannelItem{
				ID:      existingCh.ID,
				Name:    chName,
				Type:    ChannelTypeNewAPI,
				Key:     plainKey,
				BaseURL: targetBaseURL,
				Models:  modelsCSV,
				Group:   it.GroupName,
				Groups:  []string{it.GroupName},
				Tag:     ManagedChannelTag,
			}
			if err := localClient.UpdateChannel(ctx, upd); err != nil {
				return failRun("failed", err)
			}
			if existingCh.Status != 1 {
				if err := localClient.UpdateChannelStatus(ctx, existingCh.ID, 1); err != nil {
					r.broker.Publish("WARN", "CHANNEL", "启用渠道 #%d [%s] 状态返回警告: %v", existingCh.ID, chName, err)
				}
			}
			runRec.UpdatedChannels++
			channelMutations++
		} else {
			if channelMutations > 0 {
				time.Sleep(150 * time.Millisecond)
			}
			createItem := newapi.ChannelItem{
				Name:    chName,
				Type:    ChannelTypeNewAPI,
				Key:     plainKey,
				BaseURL: targetBaseURL,
				Models:  modelsCSV,
				Group:   it.GroupName,
				Groups:  []string{it.GroupName},
				Tag:     ManagedChannelTag,
			}
			if err := localClient.CreateChannel(ctx, createItem); err != nil {
				return failRun("failed", err)
			}
			runRec.CreatedChannels++
			channelMutations++
		}
	}
	if skippedUnchangedChannels > 0 {
		r.broker.Publish("INFO", "PHASE-5", "渠道差量比对完成：更新 %d 条，新建 %d 条，跳过 %d 条无变更渠道",
			runRec.UpdatedChannels, runRec.CreatedChannels, skippedUnchangedChannels)
	}

	if settings.PurgeLocalOldChannels && len(report.ChannelsToDelete) > 0 {
		for _, del := range report.ChannelsToDelete {
			if channelMutations > 0 {
				time.Sleep(150 * time.Millisecond)
			}
			if err := localClient.DeleteChannel(ctx, del.ID); err != nil {
				r.broker.Publish("WARN", "CHANNEL", "删除旧渠道 #%d [%s] 失败: %v", del.ID, del.Name, err)
			} else {
				runRec.DeletedLocalChannels++
				channelMutations++
				r.broker.Publish("INFO", "CHANNEL", "已硬删除旧渠道 #%d [%s] (原分组: %s)", del.ID, del.Name, del.Group)
			}
		}
	}

	// 仅在存在渠道新增/修改/删除时刷新绑定表与目标站路由索引，避免无变更同步反复重建缓存
	if channelMutations > 0 || len(bindByGroup) != len(activeItems) {
		latestChannels, err := localClient.ListAllChannels(ctx)
		if err == nil {
			chIDByGroup := make(map[string]newapi.ChannelItem)
			for _, ch := range latestChannels {
				if ch.Tag == ManagedChannelTag {
					chIDByGroup[ch.Group] = ch
				}
			}
			r.db.Where("1 = 1").Delete(&model.ResourceBinding{})
			for _, it := range activeItems {
				tok := chosenUpToken[it.GroupName]
				plainKey := plainKeyByGroup[it.GroupName]
				encKey, _ := r.box.Encrypt(plainKey)
				ch := chIDByGroup[it.GroupName]
				r.db.Create(&model.ResourceBinding{
					GroupName:         it.GroupName,
					UpstreamTokenID:   tok.ID,
					UpstreamTokenName: tok.Name,
					UpstreamKeyEnc:    encKey,
					UpstreamKeyMasked: crypto.MaskSecret(plainKey),
					LocalChannelID:    ch.ID,
					LocalChannelName:  ch.Name,
					SyncedAt:          time.Now(),
				})
			}
		}
		if channelMutations > 0 {
			if err := localClient.FixChannelsAbilities(ctx); err != nil {
				r.broker.Publish("WARN", "CHANNEL", "调用 /api/channel/fix 刷新路由索引返回提示: %v", err)
			}
		}
	}

	// ==================== 阶段 6：差量同步目标站分组配置与四维模型定价 ====================
	r.broker.Publish("INFO", "PHASE-6", "正在比对并同步分组定义、加价后分组倍率与 %d 个模型的四维定价...", len(pricing.Data))
	optPayloads := []struct {
		key string
		val any
	}{
		{"UserUsableGroups", targetUsableGroups},
		{"GroupRatio", targetGroupRatio},
		{"AutoGroups", targetAutoGroups},
		{"ModelRatio", targetModelRatio},
		{"CompletionRatio", targetCompletionRatio},
		{"ModelPrice", targetModelPrice},
		{"CacheRatio", targetCacheRatio},
	}
	updatedOpts := 0
	for _, item := range optPayloads {
		b, _ := json.Marshal(item.val)
		newVal := string(b)
		// 若目标站现有 JSON 配置与目标值语义一致，则跳过冗余写入
		if jsonSemanticEqual(localOpts[item.key], newVal) {
			continue
		}
		if err := localClient.UpdateOption(ctx, item.key, newVal); err != nil {
			return failRun("failed", err)
		}
		updatedOpts++
	}
	r.broker.Publish("INFO", "PHASE-6", "计费与分组配置同步完成：实际写入 %d 项，跳过 %d 项无变更配置", updatedOpts, len(optPayloads)-updatedOpts)

	// ==================== 阶段 7：数据库旧令牌清理 + 模型状态/延迟/吞吐指标同步 ====================
	if strings.TrimSpace(pgDSN) != "" {
		if settings.PurgeLocalInvalidTokens || opts.PurgeAllLegacyTokens {
			r.broker.Publish("INFO", "PHASE-7A", "正在清理目标库失效分组用户令牌并归位异常用户默认分组...")
			delToks, normUsers, pgErr := localpg.ExecuteCleanup(ctx, pgDSN, tunnel, activeGroupNames, opts.PurgeAllLegacyTokens)
			if pgErr != nil {
				r.broker.Publish("WARN", "PHASE-7A", "目标 PostgreSQL 旧令牌清理警告: %v", pgErr)
			} else {
				runRec.DeletedLocalTokens = delToks
				runRec.NormalizedUsers = normUsers
				r.broker.Publish("INFO", "PHASE-7A", "数据库令牌清理完成：硬删除旧用户令牌 %d 个，归位用户分组 %d 人", delToks, normUsers)
			}
		}

		if settings.SyncPerfMetrics {
			r.broker.Publish("INFO", "PHASE-7B", "正在并发拉取上游 %dh 模型健康状态、TTFT、延迟与吞吐 (TPS) 并写入目标库 perf_metrics...", settings.PerfSyncHours)
			perfCnt, perfErr := r.syncPerfMetricsToTarget(ctx, upClient, pgDSN, tunnel, pricing, activeGroupBool, settings)
			if perfErr != nil {
				r.broker.Publish("WARN", "PHASE-7B", "同步模型状态与性能指标警告: %v", perfErr)
			} else {
				runRec.SyncedPerfBuckets = perfCnt
				r.broker.Publish("INFO", "PHASE-7B", "已成功同步回写 %d 条模型分时状态/延迟/吞吐指标 (模式: %s)", perfCnt, settings.PerfSyncMode)
			}
		}
	}

	hashSum := sha256.Sum256(reportBytes)
	r.db.Model(&model.Connections{}).Where("id = 1").Update("last_pricing_hash", hex.EncodeToString(hashSum[:16]))

	runRec.Status = "success"
	runRec.DurationMs = time.Since(start).Milliseconds()
	r.db.Save(runRec)

	summaryMsg := fmt.Sprintf("同步成功 (耗时 %dms)：分组 %d 个、模型 %d 个 | 上游Key [+%d / %d / -%d] | 渠道 [+%d / %d / -%d] | 删旧用户Key %d 个 | 性能状态桶 %d 条 | 上游余额 $%.2f",
		runRec.DurationMs, runRec.SyncedGroups, runRec.SyncedModels,
		runRec.AddedUpTokens, runRec.ReusedUpTokens, runRec.DeletedUpTokens,
		runRec.CreatedChannels, runRec.UpdatedChannels, runRec.DeletedLocalChannels,
		runRec.DeletedLocalTokens, runRec.SyncedPerfBuckets, runRec.UpstreamBalanceUSD)
	r.broker.Publish("SUCCESS", "DONE", "%s", summaryMsg)

	hasBalanceWarn := settings.UpstreamBalanceWarnUSD > 0 && runRec.UpstreamBalanceUSD < settings.UpstreamBalanceWarnUSD
	hasPriceWarn := len(report.PriceWarnings) > 0
	hasResourceChange := runRec.AddedUpTokens > 0 || runRec.DeletedUpTokens > 0 || runRec.CreatedChannels > 0 || runRec.DeletedLocalChannels > 0 || runRec.DeletedLocalTokens > 0

	if settings.WebhookURL != "" && (hasResourceChange || hasBalanceWarn || hasPriceWarn) {
		level := notify.LevelSuccess
		title := "NewAPI-Sync-Hub 同步完成"
		if hasBalanceWarn || hasPriceWarn {
			level = notify.LevelWarning
			title = "NewAPI-Sync-Hub 同步完成（存在预警）"
		}

		balanceText := fmt.Sprintf("$%.2f", runRec.UpstreamBalanceUSD)
		if hasBalanceWarn {
			balanceText = fmt.Sprintf("**$%.2f** ⚠️（低于预警线 $%.2f）", runRec.UpstreamBalanceUSD, settings.UpstreamBalanceWarnUSD)
		}

		details := make([]string, 0, 8)
		if hasBalanceWarn {
			details = append(details, fmt.Sprintf("⚠️ 上游账户余额（$%.2f）已低于预警阈值（$%.2f），请及时充值以免影响下游调用。", runRec.UpstreamBalanceUSD, settings.UpstreamBalanceWarnUSD))
		}
		if len(report.ChannelsToCreate) > 0 {
			names := make([]string, 0, len(report.ChannelsToCreate))
			for _, item := range report.ChannelsToCreate {
				names = append(names, item.Name)
			}
			details = append(details, fmt.Sprintf("新增目标渠道 (%d)：%s", len(names), strings.Join(names, "、")))
		}
		if len(report.ChannelsToDelete) > 0 {
			names := make([]string, 0, len(report.ChannelsToDelete))
			for _, item := range report.ChannelsToDelete {
				names = append(names, item.Name)
			}
			details = append(details, fmt.Sprintf("清理失效渠道 (%d)：%s", len(names), strings.Join(names, "、")))
		}
		for i, pw := range report.PriceWarnings {
			if i >= 5 {
				details = append(details, fmt.Sprintf("其余 %d 条价格波动告警请登录控制台「审计与快照」查看", len(report.PriceWarnings)-5))
				break
			}
			details = append(details, "价格提醒："+pw)
		}

		_ = notify.SendMessage(ctx, settings.WebhookURL, notify.Message{
			Level:    level,
			Title:    title,
			Subtitle: fmt.Sprintf("触发源：%s · 本次同步总耗时 **%.2f 秒**", triggerLabel, float64(runRec.DurationMs)/1000.0),
			Fields: []notify.Field{
				{Label: "📦 活跃分组 / 模型", Value: fmt.Sprintf("%d 组 · %d 模型", runRec.SyncedGroups, runRec.SyncedModels)},
				{Label: "💰 上游剩余余额", Value: balanceText},
				{Label: "🔑 上游令牌变更", Value: fmt.Sprintf("新增 +%d · 复用 %d · 清理 -%d", runRec.AddedUpTokens, runRec.ReusedUpTokens, runRec.DeletedUpTokens)},
				{Label: "🔌 目标渠道变更", Value: fmt.Sprintf("新增 +%d · 更新 %d · 清理 -%d", runRec.CreatedChannels, runRec.UpdatedChannels, runRec.DeletedLocalChannels)},
				{Label: "🧹 失效用户令牌", Value: fmt.Sprintf("清理 %d 个", runRec.DeletedLocalTokens)},
				{Label: "📈 24h 性能指标", Value: fmt.Sprintf("回写 %d 桶", runRec.SyncedPerfBuckets)},
			},
			Details: details,
		})
	}
	return runRec, report, nil
}

// RollbackSnapshot 根据指定的历史快照 ID 一键回滚目标站分组与四维定价 Options 配置。
func (r *Reconciler) RollbackSnapshot(ctx context.Context, snapshotID uint) (*model.SyncRun, error) {
	if !r.runMu.TryLock() {
		return nil, errors.New("当前已有同步任务正在运行，无法同时执行回滚")
	}
	defer r.runMu.Unlock()
	r.setRunning(true)
	defer r.setRunning(false)

	start := time.Now()
	var snap model.Snapshot
	if err := r.db.First(&snap, snapshotID).Error; err != nil {
		return nil, fmt.Errorf("未找到快照 #%d: %w", snapshotID, err)
	}

	_, localClient, _, _, _, _, err := r.buildClients()
	if err != nil {
		return nil, err
	}
	if _, err := localClient.EnsureAuth(ctx); err != nil {
		return nil, fmt.Errorf("目标站 New API 管理员鉴权失败: %w", err)
	}

	var optsMap map[string]string
	if err := json.Unmarshal([]byte(snap.LocalOptionsJSON), &optsMap); err != nil {
		return nil, fmt.Errorf("解析快照配置数据失败: %w", err)
	}

	r.broker.Publish("WARN", "ROLLBACK", "开始回滚至快照 #%d (%s)...", snap.ID, snap.Note)
	for k, v := range optsMap {
		if k == "" {
			continue
		}
		if err := localClient.UpdateOption(ctx, k, v); err != nil {
			return nil, fmt.Errorf("回滚配置项 [%s] 失败: %w", k, err)
		}
	}

	runRec := &model.SyncRun{
		TriggerSource: "rollback",
		Status:        "success",
		SnapshotID:    snap.ID,
		DurationMs:    time.Since(start).Milliseconds(),
		CreatedAt:     start,
	}
	r.db.Create(runRec)
	r.broker.Publish("SUCCESS", "ROLLBACK", "已成功恢复快照 #%d 的全部分组与模型定价配置", snap.ID)
	return runRec, nil
}

// pruneOldSnapshots 仅保留最近 keep 份快照记录。
func (r *Reconciler) pruneOldSnapshots(keep int) {
	var snaps []model.Snapshot
	r.db.Order("id DESC").Find(&snaps)
	if len(snaps) > keep {
		ids := make([]uint, 0, len(snaps)-keep)
		for _, s := range snaps[keep:] {
			ids = append(ids, s.ID)
		}
		r.db.Delete(&model.Snapshot{}, ids)
	}
}

// extractModelsByUsableGroup 从 /api/pricing 返回的模型列表中反向聚合各公开分组支持的去重模型集合。
func extractModelsByUsableGroup(pricing *newapi.PricingResponse) map[string][]string {
	setByGroup := make(map[string]map[string]struct{})
	for _, m := range pricing.Data {
		name := strings.TrimSpace(m.ModelName)
		if name == "" {
			continue
		}
		for _, g := range m.EnableGroups {
			if _, isUsable := pricing.UsableGroup[g]; !isUsable {
				continue
			}
			if setByGroup[g] == nil {
				setByGroup[g] = make(map[string]struct{})
			}
			setByGroup[g][name] = struct{}{}
		}
	}
	out := make(map[string][]string, len(setByGroup))
	for g, mset := range setByGroup {
		arr := make([]string, 0, len(mset))
		for m := range mset {
			arr = append(arr, m)
		}
		sort.Strings(arr)
		out[g] = arr
	}
	return out
}

// filterModelsByGlob 根据逗号分隔的通配符黑名单剔除不需要同步的模型。
func filterModelsByGlob(models []string, globCSV string) []string {
	globCSV = strings.TrimSpace(globCSV)
	if globCSV == "" {
		return models
	}
	patterns := strings.Split(globCSV, ",")
	out := make([]string, 0, len(models))
	for _, m := range models {
		blocked := false
		for _, p := range patterns {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if matched, _ := filepath.Match(strings.ToLower(p), strings.ToLower(m)); matched {
				blocked = true
				break
			}
		}
		if !blocked {
			out = append(out, m)
		}
	}
	return out
}

// channelNeedsUpdate 判断目标站现有渠道与期望配置是否存在差异；无差异时跳过 PUT 写入以防触发缓存竞态。
func channelNeedsUpdate(existing newapi.ChannelItem, wantName, wantBaseURL, wantModelsCSV, wantGroup string, bound model.ResourceBinding, wantTokenID int, wantPlainKey string) bool {
	if existing.Status != 1 {
		return true
	}
	if existing.Type != ChannelTypeNewAPI {
		return true
	}
	if strings.TrimSpace(existing.Name) != strings.TrimSpace(wantName) {
		return true
	}
	if normalizeURL(existing.BaseURL) != normalizeURL(wantBaseURL) {
		return true
	}
	if strings.TrimSpace(existing.Group) != strings.TrimSpace(wantGroup) {
		return true
	}
	if strings.TrimSpace(existing.Tag) != ManagedChannelTag {
		return true
	}
	if canonicalCSV(existing.Models) != canonicalCSV(wantModelsCSV) {
		return true
	}
	// 核验上游令牌是否发生变化（New API 列表接口通常隐藏 key，需结合本地绑定表的 Token ID 判定）
	if existing.Key != "" && existing.Key != wantPlainKey {
		return true
	}
	if bound.LocalChannelID != existing.ID || bound.UpstreamTokenID != wantTokenID {
		return true
	}
	return false
}

// canonicalCSV 将逗号分隔的模型清单去重排序后归一化，用于稳定的集合等价性比对。
func canonicalCSV(csv string) string {
	parts := strings.Split(csv, ",")
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		s := strings.TrimSpace(p)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

// jsonSemanticEqual 比较两段 JSON 字符串在规范化序列化后是否语义等价，避免键顺序或空格差异导致冗余写入。
func jsonSemanticEqual(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == b {
		return true
	}
	if a == "" || b == "" {
		return false
	}
	var va, vb any
	if err := json.Unmarshal([]byte(a), &va); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(b), &vb); err != nil {
		return false
	}
	na, err1 := json.Marshal(va)
	nb, err2 := json.Marshal(vb)
	if err1 != nil || err2 != nil {
		return false
	}
	return string(na) == string(nb)
}

func formatChannelName(tpl, group string) string {
	tpl = strings.TrimSpace(tpl)
	if tpl == "" {
		tpl = "上游({group})"
	}
	if strings.Contains(tpl, "{group}") {
		return strings.ReplaceAll(tpl, "{group}", group)
	}
	return fmt.Sprintf("%s(%s)", tpl, group)
}

func parseProtectedIDs(raw string) map[int]bool {
	var arr []int
	_ = json.Unmarshal([]byte(raw), &arr)
	m := make(map[int]bool, len(arr))
	for _, id := range arr {
		if id > 0 {
			m[id] = true
		}
	}
	return m
}

func normalizeURL(u string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(u), "/"))
}

func upClientBaseURL(r *Reconciler, _ *newapi.Client) string {
	var conn model.Connections
	r.db.First(&conn, 1)
	return conn.UpBaseURL
}

func containsStr(arr []string, target string) bool {
	for _, s := range arr {
		if s == target {
			return true
		}
	}
	return false
}

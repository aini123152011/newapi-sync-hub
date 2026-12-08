/**
 * @file types/index.ts
 * @description 定义前端与 Go 后端 REST/SSE 接口严格对齐的数据模型与类型契约（含模型性能监控与跨机 SSH 隧道配置）。
 */

/** 定时调度器运行状态 */
export interface SchedulerStatus {
  enabled: boolean;
  cron_expr: string;
  next_run_at: string | null;
  future_runs: string[];
}

/** 单次同步或预演运行记录摘要 */
export interface SyncRun {
  id: number;
  /** 触发来源：cron | manual | dry_run | rollback | perf_only */
  trigger_source: string;
  /** 执行状态：running | success | failed | aborted_by_guard */
  status: string;
  added_up_tokens: number;
  reused_up_tokens: number;
  deleted_up_tokens: number;
  created_channels: number;
  updated_channels: number;
  deleted_local_channels: number;
  deleted_local_tokens: number;
  normalized_users: number;
  synced_groups: number;
  synced_models: number;
  /** 本次回写至目标站 perf_metrics 表的分时状态/延迟/吞吐桶条数 */
  synced_perf_buckets: number;
  upstream_balance_usd: number;
  error_message: string;
  snapshot_id: number;
  duration_ms: number;
  created_at: string;
}

/** 仪表盘聚合统计响应数据 */
export interface DashboardData {
  is_running: boolean;
  scheduler: SchedulerStatus;
  global_group_multiplier: number;
  sync_perf_metrics: boolean;
  ssh_enabled: boolean;
  upstream_url: string;
  upstream_user: string;
  upstream_balance_usd: number;
  upstream_balance_warn: number;
  local_url: string;
  local_auth_configured: boolean;
  active_groups_count: number;
  discovered_groups_count: number;
  managed_channels_count: number;
  recent_runs: SyncRun[];
}

/** 分组与加价工作台单行视图结构 */
export interface GroupStudioItem {
  group_name: string;
  enabled: boolean;
  has_models: boolean;
  upstream_desc: string;
  custom_description: string;
  pricing_mode: 'inherit' | 'multiplier' | 'fixed';
  custom_multiplier: number;
  fixed_ratio: number;
  upstream_ratio: number;
  effective_ratio: number;
  profit_margin_pct: number;
  inverted_warning: boolean;
  model_count: number;
  models: string[];
  in_auto_groups: boolean;
  auto_group_priority: number;
  model_blacklist_glob: string;
  /** 单分组独立上游地址覆盖（留空走全局地址，生图防 524 可填直连地址） */
  custom_base_url: string;
  upstream_token_id: number;
  upstream_key_masked: string;
  local_channel_id: number;
}

/** 上游模型四维定价项 */
export interface PricingModel {
  model_name: string;
  vendor_id: number;
  quota_type: number;
  model_ratio: number;
  model_price: number;
  owner_by: string;
  completion_ratio: number;
  cache_ratio?: number;
  enable_groups: string[];
  supported_endpoint_types: string[];
}

/** 模型性能综合均值指标 */
export interface PerfAggregate {
  avg_latency_ms: number;
  success_rate: number;
  avg_tps: number;
}

/** 单小时健康可用率采样点 */
export interface PerfSuccessPoint {
  ts: number;
  success_rate: number;
}

/** 单模型 24h 状态、延迟与吞吐汇总 */
export interface PerfModelSummary {
  model_name: string;
  avg_latency_ms: number;
  success_rate: number;
  avg_tps: number;
  recent_success_series?: PerfSuccessPoint[];
}

/** 全站模型健康与性能汇总 */
export interface PerfSummaryAllData {
  summary: PerfAggregate | null;
  window_start: number;
  window_end: number;
  models: PerfModelSummary[];
}

/** 系统全局策略配置 */
export interface SystemSettings {
  id: number;
  cron_expr: string;
  scheduler_enabled: boolean;
  global_group_multiplier: number;
  global_model_multiplier: number;
  channel_name_template: string;
  purge_upstream_old_tokens: boolean;
  purge_local_old_channels: boolean;
  purge_local_invalid_tokens: boolean;
  protected_channel_ids_json: string;
  sync_perf_metrics: boolean;
  /** fill_empty（仅补齐无本地流量空桶）| overwrite（全量对齐覆盖） */
  perf_sync_mode: 'fill_empty' | 'overwrite' | string;
  perf_sync_hours: number;
  perf_rtt_offset_ms: number;
  min_models_circuit_breaker: number;
  max_price_spike_ratio: number;
  upstream_balance_warn_usd: number;
  webhook_url: string;
}

/** 脱敏后的上下游及跨服务器 SSH 隧道连接状态 */
export interface ConnectionsView {
  up_base_url: string;
  up_username: string;
  has_up_password: boolean;
  has_up_pat: boolean;
  up_user_id: number;
  local_base_url: string;
  local_admin_user: string;
  has_local_admin_pass: boolean;
  has_local_pat: boolean;
  local_user_id: number;
  has_local_pg_dsn: boolean;
  ssh_enabled: boolean;
  ssh_host: string;
  ssh_port: number;
  ssh_user: string;
  ssh_auth_type: 'password' | 'key' | string;
  has_ssh_password: boolean;
  has_ssh_private_key: boolean;
}

/** 资源增删改动作摘要 */
export interface ResourceActionItem {
  id?: number;
  name: string;
  group?: string;
  reason: string;
}

/** 分组倍率同步前后对比项 */
export interface GroupRatioDiff {
  group_name: string;
  description: string;
  upstream_ratio: number;
  old_local_ratio: number;
  new_local_ratio: number;
  pricing_mode: string;
  model_count: number;
  action: 'add' | 'update' | 'unchanged';
}

/** Dry-Run 预演及正式同步生成的结构化 Diff 报表 */
export interface DiffReport {
  upstream_user: string;
  upstream_balance_usd: number;
  active_group_count: number;
  total_model_count: number;
  perf_sync_enabled?: boolean;
  perf_sync_mode?: string;
  perf_global_summary?: PerfAggregate | null;
  removed_local_groups: string[];
  group_diffs: GroupRatioDiff[];
  upstream_tokens_to_create: ResourceActionItem[];
  upstream_tokens_reused: ResourceActionItem[];
  upstream_tokens_to_delete: ResourceActionItem[];
  channels_to_create: ResourceActionItem[];
  channels_to_update: ResourceActionItem[];
  channels_to_delete: ResourceActionItem[];
  local_token_cleanup?: {
    invalid_token_count: number;
    total_token_count: number;
    by_group: Record<string, number>;
    orphan_user_count: number;
  };
  price_warnings: string[];
}

/** 同步前置回滚快照摘要 */
export interface SnapshotItem {
  id: number;
  sync_run_id: number;
  note: string;
  created_at: string;
}

/** SSE 实时日志单条消息 */
export interface LogEvent {
  id?: number;
  timestamp: string;
  level: 'INFO' | 'WARN' | 'ERROR' | 'SUCCESS' | string;
  phase: string;
  message: string;
}

/** 目标站渠道简要信息（用于配置保护白名单） */
export interface LocalChannelBrief {
  id: number;
  name: string;
  group: string;
  type: number;
  status: number;
  tag: string;
}

/**
 * @file api/client.ts
 * @description 封装前端统一的 HTTP 请求工具、JWT 本地存储管理及各业务模块 API 调用函数。
 */

import type {
  ConnectionsView,
  DashboardData,
  DiffReport,
  GroupStudioItem,
  LocalChannelBrief,
  PerfSummaryAllData,
  PricingModel,
  SchedulerStatus,
  SnapshotItem,
  SyncRun,
  SystemSettings,
} from '../types';

const TOKEN_STORAGE_KEY = 'newapi_sync_hub_jwt';

/** 读取本地缓存的管理员 JWT */
export function getAuthToken(): string {
  return localStorage.getItem(TOKEN_STORAGE_KEY) || '';
}

/** 保存管理员 JWT */
export function setAuthToken(token: string): void {
  localStorage.setItem(TOKEN_STORAGE_KEY, token);
}

/** 清除登录会话并触发登出事件 */
export function clearAuthToken(): void {
  localStorage.removeItem(TOKEN_STORAGE_KEY);
  window.dispatchEvent(new Event('sync-hub-unauthorized'));
}

/**
 * 统一发送 JSON API 请求并解包标准 { success, message, data } 响应。
 */
async function request<T>(path: string, options: RequestInit = {}): Promise<T> {
  const token = getAuthToken();
  const headers: Record<string, string> = {
    Accept: 'application/json',
    ...((options.headers as Record<string, string>) || {}),
  };
  if (options.body && !headers['Content-Type']) {
    headers['Content-Type'] = 'application/json';
  }
  if (token) {
    headers['Authorization'] = `Bearer ${token}`;
  }

  const resp = await fetch(path, { ...options, headers });
  const json = await resp.json().catch(() => ({}));

  if (resp.status === 401 && path !== '/api/v1/auth/login') {
    clearAuthToken();
    throw new Error(json.message || '登录会话已过期，请重新登录');
  }
  if (!resp.ok || json.success === false) {
    throw new Error(json.message || `请求失败 (HTTP ${resp.status})`);
  }
  return json.data as T;
}

/** 控制台各模块接口集合 */
export const apiClient = {
  /** 管理员登录 */
  login(username: string, password: string) {
    return request<{ token: string; username: string }>('/api/v1/auth/login', {
      method: 'POST',
      body: JSON.stringify({ username, password }),
    });
  },

  /** 获取总览监控台数据 */
  getDashboard() {
    return request<DashboardData>('/api/v1/dashboard');
  },

  /** 获取全局策略与脱敏连接状态 */
  getSettings() {
    return request<{
      settings: SystemSettings;
      scheduler: SchedulerStatus;
      connections: ConnectionsView;
    }>('/api/v1/settings');
  },

  /** 更新全局策略、性能同步规则、连接凭据及 SSH 隧道配置 */
  updateSettings(payload: Record<string, unknown>) {
    return request<void>('/api/v1/settings', {
      method: 'PUT',
      body: JSON.stringify(payload),
    });
  },

  /** 一键实测上下游与目标 PostgreSQL（直连或经由 SSH 隧道）连通性 */
  testConnections() {
    return request<{
      upstream: { ok: boolean; message: string; username?: string; balance_usd?: number };
      local_api: { ok: boolean; message: string; username?: string; channel_count?: number };
      local_pg: { ok: boolean; message: string };
    }>('/api/v1/settings/test', { method: 'POST' });
  },

  /** 发送 Webhook 测试消息 */
  testWebhook(webhook_url: string) {
    return request<void>('/api/v1/settings/test-webhook', {
      method: 'POST',
      body: JSON.stringify({ webhook_url }),
    });
  },

  /** 热更新定时同步调度配置 */
  updateScheduler(enabled: boolean, cron_expr: string) {
    return request<SchedulerStatus>('/api/v1/scheduler', {
      method: 'PUT',
      body: JSON.stringify({ enabled, cron_expr }),
    });
  },

  /** 拉取上游分组与单分组加价策略合并视图 */
  getGroups() {
    return request<{
      global_group_multiplier: number;
      upstream_balance_usd: number;
      items: GroupStudioItem[];
    }>('/api/v1/groups');
  },

  /** 批量保存全局加价乘数与单分组加价规则 */
  saveGroupsBatch(global_group_multiplier: number, policies: Partial<GroupStudioItem>[]) {
    return request<void>('/api/v1/groups/batch', {
      method: 'PUT',
      body: JSON.stringify({ global_group_multiplier, policies }),
    });
  },

  /** 拉取上游全量模型四维定价清单及近 24h 模型状态、延迟与吞吐汇总 */
  getModels() {
    return request<{
      pricing_version: string;
      group_ratio: Record<string, number>;
      usable_group: Record<string, string>;
      models: PricingModel[];
      perf_summary?: PerfSummaryAllData | null;
    }>('/api/v1/models');
  },

  /** 获取当前目标站渠道列表 */
  getLocalChannels() {
    return request<LocalChannelBrief[]>('/api/v1/local/channels');
  },

  /** 执行零写入 Dry-Run 差异预演 */
  previewSync(purge_all_legacy_tokens = false) {
    return request<{ run: SyncRun; report: DiffReport }>('/api/v1/sync/preview', {
      method: 'POST',
      body: JSON.stringify({ purge_all_legacy_tokens }),
    });
  },

  /** 异步启动正式七阶段同步任务 */
  executeSync(purge_all_legacy_tokens = false) {
    return request<void>('/api/v1/sync/execute', {
      method: 'POST',
      body: JSON.stringify({ purge_all_legacy_tokens }),
    });
  },

  /** 独立快速同步上游模型健康状态、TTFT、延迟与吞吐至目标库 perf_metrics */
  syncPerfOnly() {
    return request<void>('/api/v1/sync/perf', {
      method: 'POST',
    });
  },

  /** 获取历史同步运行记录 */
  listRuns() {
    return request<SyncRun[]>('/api/v1/runs');
  },

  /** 获取单次同步详情及完整 Diff 报表 */
  getRunDetail(id: number) {
    return request<{ run: SyncRun; report: DiffReport | null }>(`/api/v1/runs/${id}`);
  },

  /** 获取前置回滚快照列表 */
  listSnapshots() {
    return request<SnapshotItem[]>('/api/v1/snapshots');
  },

  /** 执行一键快照回滚 */
  rollbackSnapshot(id: number) {
    return request<SyncRun>(`/api/v1/snapshots/${id}/rollback`, {
      method: 'POST',
    });
  },
};

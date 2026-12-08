/**
 * @file pages/SettingsPage.tsx
 * @description 调度、清理、性能同步与异地 SSH 隧道连接设置页：
 * 1. 动态热更新定时同步策略（默认 1 小时）；
 * 2. 上游与目标 New API / PostgreSQL 凭据配置（支持异地独立服务器部署的内置 SSH 加密数据库隧道，无需开放 5432 端口）；
 * 3. 上游模型健康状态、TTFT、总延迟与吞吐 (perf_metrics) 同步模式配置；
 * 4. 上下游旧令牌、旧渠道硬删除开关与保护白名单。
 */

import React, { useCallback, useEffect, useState } from 'react';
import {
  Activity,
  Bell,
  CheckCircle2,
  Clock,
  Link2,
  RefreshCw,
  Save,
  Server,
  ShieldAlert,
  Trash2,
  XCircle,
} from 'lucide-react';
import { apiClient } from '../api/client';
import type { ConnectionsView, LocalChannelBrief, SchedulerStatus, SystemSettings } from '../types';

interface SettingsPageProps {
  /** 全局通知回调 */
  onToast: (msg: string, type?: 'success' | 'error') => void;
  /** 打开底部实时同步日志面板回调 */
  onOpenLogs: () => void;
}

/** 调度、性能同步、异地 SSH 隧道与清理设置页面 */
export const SettingsPage: React.FC<SettingsPageProps> = ({ onToast, onOpenLogs }) => {
  const [settings, setSettings] = useState<SystemSettings | null>(null);
  const [sched, setSched] = useState<SchedulerStatus | null>(null);
  const [connView, setConnView] = useState<ConnectionsView | null>(null);
  const [localChannels, setLocalChannels] = useState<LocalChannelBrief[]>([]);
  const [protectedIds, setProtectedIds] = useState<number[]>([]);

  // 敏感凭据增量输入框（留空保持已加密原值不覆盖）
  const [upPassword, setUpPassword] = useState('');
  const [upPat, setUpPat] = useState('');
  const [localAdminPass, setLocalAdminPass] = useState('');
  const [localPat, setLocalPat] = useState('');
  const [localPgDsn, setLocalPgDsn] = useState('');
  const [sshPassword, setSshPassword] = useState('');
  const [sshPrivateKey, setSshPrivateKey] = useState('');
  const [sshPassphrase, setSshPassphrase] = useState('');

  const [savingSched, setSavingSched] = useState(false);
  const [savingAll, setSavingAll] = useState(false);
  const [testingConn, setTestingConn] = useState(false);
  const [testingWebhook, setTestingWebhook] = useState(false);
  const [testResult, setTestResult] = useState<{
    upstream: { ok: boolean; message: string; username?: string; balance_usd?: number };
    local_api: { ok: boolean; message: string; username?: string; channel_count?: number };
    local_pg: { ok: boolean; message: string };
  } | null>(null);

  /** 加载全部设置与目标站渠道列表 */
  const loadAll = useCallback(async () => {
    try {
      const res = await apiClient.getSettings();
      setSettings(res.settings);
      setSched(res.scheduler);
      setConnView(res.connections);
      try {
        const parsed = JSON.parse(res.settings.protected_channel_ids_json || '[]');
        if (Array.isArray(parsed)) setProtectedIds(parsed);
      } catch {
        setProtectedIds([]);
      }
      apiClient
        .getLocalChannels()
        .then((chs) => setLocalChannels(chs || []))
        .catch(() => {});
    } catch (err) {
      onToast(err instanceof Error ? err.message : '加载设置失败', 'error');
    }
  }, [onToast]);

  useEffect(() => {
    loadAll();
  }, [loadAll]);

  /** 热更新定时同步周期与启用状态 */
  const handleSaveScheduler = async () => {
    if (!sched) return;
    setSavingSched(true);
    try {
      const updated = await apiClient.updateScheduler(sched.enabled, sched.cron_expr);
      setSched(updated);
      onToast('定时调度配置已热更新并立即生效');
    } catch (err) {
      onToast(err instanceof Error ? err.message : '更新定时策略失败', 'error');
    } finally {
      setSavingSched(false);
    }
  };

  /** 保存连接凭据（含 SSH 隧道）、性能同步规则、硬删除开关与风控配置 */
  const handleSaveSettings = async () => {
    if (!settings || !connView) return;
    setSavingAll(true);
    try {
      await apiClient.updateSettings({
        settings: {
          ...settings,
          protected_channel_ids_json: JSON.stringify(protectedIds),
        },
        connections: {
          up_base_url: connView.up_base_url,
          up_username: connView.up_username,
          up_password: upPassword,
          up_pat_token: upPat,
          local_base_url: connView.local_base_url,
          local_admin_user: connView.local_admin_user,
          local_admin_pass: localAdminPass,
          local_pat_token: localPat,
          local_user_id: connView.local_user_id,
          local_pg_dsn: localPgDsn,
          ssh_enabled: connView.ssh_enabled,
          ssh_host: connView.ssh_host,
          ssh_port: connView.ssh_port,
          ssh_user: connView.ssh_user,
          ssh_auth_type: connView.ssh_auth_type,
          ssh_password: sshPassword,
          ssh_private_key: sshPrivateKey,
          ssh_passphrase: sshPassphrase,
        },
      });
      setUpPassword('');
      setUpPat('');
      setLocalAdminPass('');
      setLocalPat('');
      setLocalPgDsn('');
      setSshPassword('');
      setSshPrivateKey('');
      setSshPassphrase('');
      onToast('系统设置与加密凭据已保存');
      await loadAll();
    } catch (err) {
      onToast(err instanceof Error ? err.message : '保存设置失败', 'error');
    } finally {
      setSavingAll(false);
    }
  };

  /** 先自动保存连接变更，再执行三方连通性实时校验（自动测试 SSH 隧道） */
  const handleTestConnections = async () => {
    setTestingConn(true);
    setTestResult(null);
    try {
      await handleSaveSettings();
      const res = await apiClient.testConnections();
      setTestResult(res);
      if (res.upstream.ok && res.local_api.ok && res.local_pg.ok) {
        onToast('上下游与目标数据库三方连通性校验全部通过！');
      } else {
        onToast('部分连接未通过校验，请查看下方诊断结果', 'error');
      }
    } catch (err) {
      onToast(err instanceof Error ? err.message : '连通性测试异常', 'error');
    } finally {
      setTestingConn(false);
    }
  };

  /** 切换某个目标站渠道是否在受保护白名单中 */
  const toggleProtectedChannel = (id: number) => {
    setProtectedIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  };

  /** 触发首次全量清空全部历史旧用户令牌并执行同步 */
  const handlePurgeAllLegacyTokensSync = async () => {
    const ok = window.confirm(
      '高危操作确认：此操作将在同步完成后，直接硬删除目标库中全部历史用户旧令牌（含 default 组旧令牌），所有用户需在更新后的分组下重新创建令牌。确认立即执行吗？'
    );
    if (!ok) return;
    onOpenLogs();
    try {
      await apiClient.executeSync(true);
      onToast('已启动包含「全量清空历史用户令牌」的正式同步任务');
    } catch (err) {
      onToast(err instanceof Error ? err.message : '启动失败', 'error');
    }
  };

  if (!settings || !sched || !connView) {
    return <div className="py-16 text-center text-xs text-slate-400">正在加载系统配置...</div>;
  }

  return (
    <div className="space-y-6">
      {/* 1. 动态定时同步调度配置卡片 */}
      <div className="rounded-xl border border-slate-200 bg-white p-6 shadow-xs">
        <div className="flex flex-wrap items-center justify-between gap-4 border-b border-slate-100 pb-4">
          <div className="flex items-center gap-2.5">
            <Clock className="h-5 w-5 text-indigo-600" />
            <div>
              <h3 className="text-sm font-bold text-slate-900">定时同步调度设置（支持热更新，默认每 1 小时）</h3>
              <p className="text-xs text-slate-500">支持标准 5 段 Cron 表达式或 @every 间隔语法，修改后无需重启容器立即生效。</p>
            </div>
          </div>
          <button
            onClick={handleSaveScheduler}
            disabled={savingSched}
            className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-2 text-xs font-semibold text-white hover:bg-indigo-700 disabled:opacity-50"
          >
            <Save className="h-3.5 w-3.5" />
            {savingSched ? '应用中...' : '应用定时配置'}
          </button>
        </div>

        <div className="mt-4 grid grid-cols-1 gap-4 md:grid-cols-2">
          <div className="space-y-3">
            <label className="inline-flex cursor-pointer items-center gap-2 text-xs font-semibold text-slate-800">
              <input
                type="checkbox"
                checked={sched.enabled}
                onChange={(e) => setSched({ ...sched, enabled: e.target.checked })}
                className="h-4 w-4 rounded border-slate-300 text-indigo-600"
              />
              启用后台自动定时同步
            </label>

            <div>
              <label className="mb-1 block text-xs font-medium text-slate-600">Cron 表达式 / 快捷预设：</label>
              <input
                type="text"
                value={sched.cron_expr}
                onChange={(e) => setSched({ ...sched, cron_expr: e.target.value })}
                className="w-full rounded-lg border border-slate-300 px-3 py-2 font-mono text-xs font-bold text-slate-800 focus:border-indigo-500 focus:outline-none"
                placeholder="0 * * * *"
              />
              <div className="mt-2 flex flex-wrap gap-1.5">
                {[
                  { label: '每 15 分钟', expr: '*/15 * * * *' },
                  { label: '每 30 分钟', expr: '*/30 * * * *' },
                  { label: '每 1 小时 (默认)', expr: '0 * * * *' },
                  { label: '每 3 小时', expr: '0 */3 * * *' },
                  { label: '每 6 小时', expr: '0 */6 * * *' },
                  { label: '每 12 小时', expr: '0 */12 * * *' },
                ].map((p) => (
                  <button
                    key={p.expr}
                    type="button"
                    onClick={() => setSched({ ...sched, cron_expr: p.expr })}
                    className={`rounded-md px-2.5 py-1 text-xs font-medium ${
                      sched.cron_expr === p.expr
                        ? 'bg-indigo-600 text-white'
                        : 'bg-slate-100 text-slate-600 hover:bg-slate-200'
                    }`}
                  >
                    {p.label}
                  </button>
                ))}
              </div>
            </div>
          </div>

          <div className="rounded-lg border border-slate-200 bg-slate-50 p-4 text-xs">
            <div className="font-semibold text-slate-700">未来 3 次计划触发时间预览：</div>
            {sched.future_runs && sched.future_runs.length > 0 ? (
              <ul className="mt-2 space-y-1 font-mono text-slate-600">
                {sched.future_runs.map((t, idx) => (
                  <li key={idx}>
                    第 {idx + 1} 次：{t}
                  </li>
                ))}
              </ul>
            ) : (
              <div className="mt-2 text-slate-400">保存后自动计算触发时间</div>
            )}
          </div>
        </div>
      </div>

      {/* 2. 上游、目标站与跨服务器 SSH 隧道连接卡片 */}
      <div className="rounded-xl border border-slate-200 bg-white p-6 shadow-xs">
        <div className="flex flex-wrap items-center justify-between gap-4 border-b border-slate-100 pb-4">
          <div className="flex items-center gap-2.5">
            <Link2 className="h-5 w-5 text-indigo-600" />
            <div>
              <h3 className="text-sm font-bold text-slate-900">
                上游与目标站连接凭据（支持同机部署与异地服务器 SSH 隧道部署）
              </h3>
              <p className="text-xs text-slate-500">
                所有密码、令牌与 SSH 私钥均经 AES-256-GCM 加密入库；输入框留空表示保持原密文不变。
              </p>
            </div>
          </div>
          <button
            onClick={handleTestConnections}
            disabled={testingConn}
            className="inline-flex items-center gap-1.5 rounded-lg border border-indigo-200 bg-indigo-50 px-3.5 py-2 text-xs font-semibold text-indigo-700 hover:bg-indigo-100"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${testingConn ? 'animate-spin' : ''}`} />
            {testingConn ? '正在保存并检测...' : '保存并实测三方连通性'}
          </button>
        </div>

        {/* 连通性诊断反馈条 */}
        {testResult && (
          <div className="mt-4 grid grid-cols-1 gap-3 md:grid-cols-3">
            {[
              { title: '上游 New API', item: testResult.upstream },
              { title: '目标站 New API 管理接口', item: testResult.local_api },
              { title: '目标站 PostgreSQL (令牌清理/性能回写)', item: testResult.local_pg },
            ].map((b) => (
              <div
                key={b.title}
                className={`rounded-lg border p-3 text-xs ${
                  b.item.ok ? 'border-emerald-200 bg-emerald-50 text-emerald-900' : 'border-rose-200 bg-rose-50 text-rose-900'
                }`}
              >
                <div className="flex items-center gap-1.5 font-bold">
                  {b.item.ok ? (
                    <CheckCircle2 className="h-4 w-4 text-emerald-600" />
                  ) : (
                    <XCircle className="h-4 w-4 text-rose-600" />
                  )}
                  {b.title}
                </div>
                <div className="mt-1 break-all">{b.item.message}</div>
              </div>
            ))}
          </div>
        )}

        <div className="mt-5 grid grid-cols-1 gap-6 md:grid-cols-2">
          {/* 上游配置列 */}
          <div className="space-y-3">
            <h4 className="text-xs font-bold text-slate-800">上游源站 (Source New API)</h4>
            <div>
              <label className="mb-1 block text-xs text-slate-600">上游地址</label>
              <input
                type="text"
                value={connView.up_base_url}
                onChange={(e) => setConnView({ ...connView, up_base_url: e.target.value })}
                className="w-full rounded-lg border border-slate-200 px-3 py-2 font-mono text-xs"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs text-slate-600">上游账号 / 邮箱</label>
              <input
                type="text"
                value={connView.up_username}
                onChange={(e) => setConnView({ ...connView, up_username: e.target.value })}
                className="w-full rounded-lg border border-slate-200 px-3 py-2 text-xs"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs text-slate-600">
                上游登录密码 {connView.has_up_password && <span className="text-emerald-600">(已加密保存，留空不修改)</span>}
              </label>
              <input
                type="password"
                value={upPassword}
                onChange={(e) => setUpPassword(e.target.value)}
                placeholder={connView.has_up_password ? '••••••••' : '输入上游登录密码'}
                className="w-full rounded-lg border border-slate-200 px-3 py-2 text-xs"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs text-slate-600">
                上游访问令牌 PAT（可选）
                {connView.has_up_pat && <span className="ml-1 text-emerald-600">(已配置)</span>}
              </label>
              <input
                type="password"
                value={upPat}
                onChange={(e) => setUpPat(e.target.value)}
                placeholder="可选 PAT 令牌"
                className="w-full rounded-lg border border-slate-200 px-3 py-2 font-mono text-xs"
              />
            </div>
          </div>

          {/* 目标站配置列（含异地 SSH 隧道） */}
          <div className="space-y-3">
            <h4 className="text-xs font-bold text-slate-800">目标站 (Target New API — 支持同机内网或异地公网地址)</h4>
            <div>
              <label className="mb-1 block text-xs text-slate-600">
                目标站地址（同机填 http://new-api:3000，异地部署填目标公网域名/IP）
              </label>
              <input
                type="text"
                value={connView.local_base_url}
                onChange={(e) => setConnView({ ...connView, local_base_url: e.target.value })}
                className="w-full rounded-lg border border-slate-200 px-3 py-2 font-mono text-xs"
              />
            </div>
            <div className="grid grid-cols-3 gap-2">
              <div className="col-span-2">
                <label className="mb-1 block text-xs text-slate-600">目标站 Root 管理员用户名</label>
                <input
                  type="text"
                  value={connView.local_admin_user}
                  onChange={(e) => setConnView({ ...connView, local_admin_user: e.target.value })}
                  className="w-full rounded-lg border border-slate-200 px-3 py-2 text-xs"
                />
              </div>
              <div>
                <label className="mb-1 block text-xs text-slate-600">管理员 User ID</label>
                <input
                  type="number"
                  value={connView.local_user_id}
                  onChange={(e) => setConnView({ ...connView, local_user_id: parseInt(e.target.value, 10) || 1 })}
                  className="w-full rounded-lg border border-slate-200 px-3 py-2 font-mono text-xs"
                />
              </div>
            </div>
            <div>
              <label className="mb-1 block text-xs text-slate-600">
                目标站管理员登录密码{' '}
                {connView.has_local_admin_pass ? (
                  <span className="text-emerald-600">(已加密保存，留空不修改)</span>
                ) : (
                  <span className="text-amber-600">(请填写管理员密码，或填写下方 PAT 令牌)</span>
                )}
              </label>
              <input
                type="password"
                value={localAdminPass}
                onChange={(e) => setLocalAdminPass(e.target.value)}
                placeholder={connView.has_local_admin_pass ? '••••••••' : '输入目标站 Root 管理员登录密码'}
                className="w-full rounded-lg border border-slate-200 px-3 py-2 text-xs"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs text-slate-600">
                目标站管理员 PAT 令牌（可选，与密码二选一）
                {connView.has_local_pat && <span className="ml-1 text-emerald-600">(已配置)</span>}
              </label>
              <input
                type="password"
                value={localPat}
                onChange={(e) => setLocalPat(e.target.value)}
                placeholder="可选管理员 PAT 令牌"
                className="w-full rounded-lg border border-slate-200 px-3 py-2 font-mono text-xs"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs text-slate-600">
                目标 PostgreSQL 连接串（支持直接写容器名如 new-api-postgres）{' '}
                {connView.has_local_pg_dsn && <span className="text-emerald-600">(已加密保存)</span>}
              </label>
              <input
                type="password"
                value={localPgDsn}
                onChange={(e) => setLocalPgDsn(e.target.value)}
                placeholder={connView.has_local_pg_dsn ? '已配置，留空保持不变' : 'postgresql://root:pass@new-api-postgres:5432/new-api'}
                className="w-full rounded-lg border border-slate-200 px-3 py-2 font-mono text-xs"
              />
            </div>

            {/* 异地独立服务器部署：内置 SSH 数据库加密隧道面板 */}
            <div className="rounded-xl border border-indigo-200 bg-indigo-50/40 p-3.5">
              <label className="flex cursor-pointer items-center gap-2 text-xs font-bold text-indigo-950">
                <input
                  type="checkbox"
                  checked={connView.ssh_enabled}
                  onChange={(e) => setConnView({ ...connView, ssh_enabled: e.target.checked })}
                  className="h-4 w-4 rounded border-indigo-300 text-indigo-600"
                />
                <Server className="h-3.5 w-3.5 text-indigo-600" />
                跨服务器部署：启用内置 SSH 隧道连接目标 PostgreSQL（免开放 5432 端口）
              </label>
              <p className="mt-1 pl-6 text-[11px] text-slate-500">
                当本项目部署在另一台服务器时开启，自动通过加密 SSH 隧道自动解析并连接远端 Docker 内的 PostgreSQL 容器。
              </p>

              {connView.ssh_enabled && (
                <div className="mt-3 space-y-2.5 border-t border-indigo-100 pt-3 text-xs">
                  <div className="grid grid-cols-3 gap-2">
                    <div className="col-span-2">
                      <label className="mb-1 block text-slate-600">目标服务器 SSH IP / 域名</label>
                      <input
                        type="text"
                        value={connView.ssh_host}
                        onChange={(e) => setConnView({ ...connView, ssh_host: e.target.value })}
                        placeholder="例如 203.0.113.10"
                        className="w-full rounded border border-slate-200 bg-white px-2.5 py-1.5 font-mono text-xs"
                      />
                    </div>
                    <div>
                      <label className="mb-1 block text-slate-600">SSH 端口</label>
                      <input
                        type="number"
                        value={connView.ssh_port}
                        onChange={(e) => setConnView({ ...connView, ssh_port: parseInt(e.target.value, 10) || 22 })}
                        className="w-full rounded border border-slate-200 bg-white px-2.5 py-1.5 font-mono text-xs"
                      />
                    </div>
                  </div>

                  <div className="grid grid-cols-2 gap-2">
                    <div>
                      <label className="mb-1 block text-slate-600">SSH 用户名</label>
                      <input
                        type="text"
                        value={connView.ssh_user}
                        onChange={(e) => setConnView({ ...connView, ssh_user: e.target.value })}
                        placeholder="root"
                        className="w-full rounded border border-slate-200 bg-white px-2.5 py-1.5 font-mono text-xs"
                      />
                    </div>
                    <div>
                      <label className="mb-1 block text-slate-600">认证方式</label>
                      <select
                        value={connView.ssh_auth_type}
                        onChange={(e) => setConnView({ ...connView, ssh_auth_type: e.target.value })}
                        className="w-full rounded border border-slate-200 bg-white px-2.5 py-1.5 text-xs"
                      >
                        <option value="password">SSH 密码认证</option>
                        <option value="key">SSH PEM 私钥认证</option>
                      </select>
                    </div>
                  </div>

                  {connView.ssh_auth_type === 'key' ? (
                    <div className="space-y-2">
                      <div>
                        <label className="mb-1 block text-slate-600">
                          SSH 私钥 (PEM) {connView.has_ssh_private_key && <span className="text-emerald-600">(已保存)</span>}
                        </label>
                        <textarea
                          rows={3}
                          value={sshPrivateKey}
                          onChange={(e) => setSshPrivateKey(e.target.value)}
                          placeholder="-----BEGIN OPENSSH PRIVATE KEY----- ..."
                          className="w-full rounded border border-slate-200 bg-white p-2 font-mono text-[11px]"
                        />
                      </div>
                      <div>
                        <label className="mb-1 block text-slate-600">私钥口令 Passphrase（无口令留空）</label>
                        <input
                          type="password"
                          value={sshPassphrase}
                          onChange={(e) => setSshPassphrase(e.target.value)}
                          className="w-full rounded border border-slate-200 bg-white px-2.5 py-1.5 text-xs"
                        />
                      </div>
                    </div>
                  ) : (
                    <div>
                      <label className="mb-1 block text-slate-600">
                        SSH 登录密码 {connView.has_ssh_password && <span className="text-emerald-600">(已保存，留空不修改)</span>}
                      </label>
                      <input
                        type="password"
                        value={sshPassword}
                        onChange={(e) => setSshPassword(e.target.value)}
                        placeholder={connView.has_ssh_password ? '••••••••' : '输入目标服务器 SSH 密码'}
                        className="w-full rounded border border-slate-200 bg-white px-2.5 py-1.5 text-xs"
                      />
                    </div>
                  )}
                </div>
              )}
            </div>
          </div>
        </div>
      </div>

      {/* 3. 模型状态/延迟/吞吐 (perf_metrics) 同步设置卡片 */}
      <div className="rounded-xl border border-slate-200 bg-white p-6 shadow-xs">
        <div className="mb-4 flex items-center gap-2.5 border-b border-slate-100 pb-4">
          <Activity className="h-5 w-5 text-emerald-600" />
          <div>
            <h3 className="text-sm font-bold text-slate-900">
              上游模型状态、首字延迟 (TTFT)、总延迟与吞吐 (TPS) 同步设置
            </h3>
            <p className="text-xs text-slate-500">
              将上游分时健康与吞吐曲线自动回写至目标站 perf_metrics 表，使下游用户在前台直接看到 24h 健康绿条、延迟与 TPS。
            </p>
          </div>
        </div>

        <div className="grid grid-cols-1 gap-4 text-xs md:grid-cols-4">
          <div className="flex items-center">
            <label className="inline-flex cursor-pointer items-center gap-2 font-semibold text-slate-800">
              <input
                type="checkbox"
                checked={settings.sync_perf_metrics}
                onChange={(e) => setSettings({ ...settings, sync_perf_metrics: e.target.checked })}
                className="h-4 w-4 rounded border-slate-300 text-emerald-600"
              />
              随同步自动回写性能状态
            </label>
          </div>

          <div>
            <label className="mb-1 block text-slate-600">回写合并模式</label>
            <select
              value={settings.perf_sync_mode || 'fill_empty'}
              onChange={(e) => setSettings({ ...settings, perf_sync_mode: e.target.value })}
              className="w-full rounded-lg border border-slate-200 bg-white px-3 py-2 text-xs"
            >
              <option value="fill_empty">仅补齐无本地流量空桶 (推荐)</option>
              <option value="overwrite">全量覆盖对齐上游指标</option>
            </select>
          </div>

          <div>
            <label className="mb-1 block text-slate-600">拉取时间窗口 (小时)</label>
            <select
              value={settings.perf_sync_hours || 24}
              onChange={(e) => setSettings({ ...settings, perf_sync_hours: parseInt(e.target.value, 10) || 24 })}
              className="w-full rounded-lg border border-slate-200 bg-white px-3 py-2 text-xs"
            >
              <option value={24}>最近 24 小时 (默认)</option>
              <option value={48}>最近 48 小时</option>
              <option value={72}>最近 72 小时</option>
              <option value={168}>最近 7 天 (168 小时)</option>
            </select>
          </div>

          <div>
            <label className="mb-1 block text-slate-600">跨机网络 RTT 延迟补偿 (ms)</label>
            <input
              type="number"
              min={0}
              value={settings.perf_rtt_offset_ms || 0}
              onChange={(e) => setSettings({ ...settings, perf_rtt_offset_ms: parseInt(e.target.value, 10) || 0 })}
              className="w-full rounded-lg border border-slate-200 px-3 py-2 font-mono text-xs"
              placeholder="0"
            />
          </div>
        </div>
      </div>

      {/* 4. 硬删除清理策略、风控熔断与告警通知卡片 */}
      <div className="rounded-xl border border-slate-200 bg-white p-6 shadow-xs">
        <div className="mb-4 flex items-center gap-2.5 border-b border-slate-100 pb-4">
          <ShieldAlert className="h-5 w-5 text-rose-600" />
          <div>
            <h3 className="text-sm font-bold text-slate-900">硬删除清理规则、防误删熔断护栏与告警</h3>
            <p className="text-xs text-slate-500">精确控制上下游冗余令牌与目标站旧渠道、旧用户令牌的硬删除行为。</p>
          </div>
        </div>

        <div className="grid grid-cols-1 gap-6 md:grid-cols-2">
          <div className="space-y-3.5 text-xs">
            <label className="flex cursor-pointer items-start gap-2.5">
              <input
                type="checkbox"
                checked={settings.purge_upstream_old_tokens}
                onChange={(e) => setSettings({ ...settings, purge_upstream_old_tokens: e.target.checked })}
                className="mt-0.5 h-4 w-4 rounded border-slate-300 text-indigo-600"
              />
              <div>
                <div className="font-semibold text-slate-800">直接硬删除上游旧令牌与冗余令牌</div>
                <div className="text-slate-500">自动清理上游账号下所属分组已下线、0 模型或同组重复的多余 API Key。</div>
              </div>
            </label>

            <label className="flex cursor-pointer items-start gap-2.5">
              <input
                type="checkbox"
                checked={settings.purge_local_old_channels}
                onChange={(e) => setSettings({ ...settings, purge_local_old_channels: e.target.checked })}
                className="mt-0.5 h-4 w-4 rounded border-slate-300 text-indigo-600"
              />
              <div>
                <div className="font-semibold text-slate-800">直接硬删除目标站旧渠道（非当前活跃上游分组渠道）</div>
                <div className="text-slate-500">保持渠道池干净纯粹；如有特殊自留渠道可在下方勾选保护白名单。</div>
              </div>
            </label>

            <label className="flex cursor-pointer items-start gap-2.5">
              <input
                type="checkbox"
                checked={settings.purge_local_invalid_tokens}
                onChange={(e) => setSettings({ ...settings, purge_local_invalid_tokens: e.target.checked })}
                className="mt-0.5 h-4 w-4 rounded border-slate-300 text-indigo-600"
              />
              <div>
                <div className="font-semibold text-slate-800">直接硬删除绑定在失效旧分组上的用户令牌</div>
                <div className="text-slate-500">日常同步自动清理指向已删除分组的无效用户 Key，并将孤儿分组用户归位至 default。</div>
              </div>
            </label>

            {localChannels.length > 0 && (
              <div className="rounded-lg border border-slate-200 bg-slate-50 p-3">
                <div className="mb-1.5 font-semibold text-slate-700">受保护不被删除的渠道白名单（默认全不选）：</div>
                <div className="flex max-h-28 flex-wrap gap-1.5 overflow-y-auto">
                  {localChannels.map((ch) => (
                    <label
                      key={ch.id}
                      className={`inline-flex cursor-pointer items-center gap-1 rounded border px-2 py-0.5 text-[11px] ${
                        protectedIds.includes(ch.id)
                          ? 'border-indigo-400 bg-indigo-50 text-indigo-800'
                          : 'border-slate-200 bg-white text-slate-600'
                      }`}
                    >
                      <input
                        type="checkbox"
                        checked={protectedIds.includes(ch.id)}
                        onChange={() => toggleProtectedChannel(ch.id)}
                      />
                      #{ch.id} {ch.name}
                    </label>
                  ))}
                </div>
              </div>
            )}

            <div className="rounded-lg border border-rose-200 bg-rose-50/60 p-3">
              <div className="flex items-center justify-between gap-2">
                <div>
                  <div className="font-semibold text-rose-900">首次上线全量清空历史用户令牌</div>
                  <div className="text-[11px] text-rose-700">一次性删除全部存量旧令牌（含 default 组旧令牌）并同步。</div>
                </div>
                <button
                  type="button"
                  onClick={handlePurgeAllLegacyTokensSync}
                  className="inline-flex shrink-0 items-center gap-1 rounded-lg bg-rose-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-rose-700"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                  全量清空并同步
                </button>
              </div>
            </div>
          </div>

          <div className="space-y-3 text-xs">
            <div className="grid grid-cols-2 gap-3">
              <div>
                <label className="mb-1 block text-slate-600">托管渠道命名模板</label>
                <input
                  type="text"
                  value={settings.channel_name_template}
                  onChange={(e) => setSettings({ ...settings, channel_name_template: e.target.value })}
                  className="w-full rounded-lg border border-slate-200 px-3 py-2 text-xs"
                />
              </div>
              <div>
                <label className="mb-1 block text-slate-600">最小模型数熔断阈值</label>
                <input
                  type="number"
                  min={1}
                  value={settings.min_models_circuit_breaker}
                  onChange={(e) =>
                    setSettings({ ...settings, min_models_circuit_breaker: parseInt(e.target.value, 10) || 10 })
                  }
                  className="w-full rounded-lg border border-slate-200 px-3 py-2 font-mono text-xs"
                />
              </div>
            </div>

            <div className="grid grid-cols-2 gap-3">
              <div>
                <label className="mb-1 block text-slate-600">上游低余额预警线 (USD)</label>
                <input
                  type="number"
                  step="0.5"
                  value={settings.upstream_balance_warn_usd}
                  onChange={(e) =>
                    setSettings({ ...settings, upstream_balance_warn_usd: parseFloat(e.target.value) || 0 })
                  }
                  className="w-full rounded-lg border border-slate-200 px-3 py-2 font-mono text-xs"
                />
              </div>
              <div>
                <label className="mb-1 block text-slate-600">单模型暴涨告警倍数</label>
                <input
                  type="number"
                  step="0.5"
                  min={1.5}
                  value={settings.max_price_spike_ratio}
                  onChange={(e) =>
                    setSettings({ ...settings, max_price_spike_ratio: parseFloat(e.target.value) || 5 })
                  }
                  className="w-full rounded-lg border border-slate-200 px-3 py-2 font-mono text-xs"
                />
              </div>
            </div>

            <div>
              <label className="mb-1 block text-slate-600">
                Webhook 告警推送地址（支持 Server酱 / 飞书 / 钉钉 / 企微 / 通用 JSON）
              </label>
              <div className="flex gap-2">
                <input
                  type="text"
                  value={settings.webhook_url}
                  onChange={(e) => setSettings({ ...settings, webhook_url: e.target.value })}
                  placeholder="https://sctapi.ftqq.com/SCTxxx.send 或直接填 SendKey"
                  className="flex-1 rounded-lg border border-slate-200 px-3 py-2 font-mono text-xs"
                />
                <button
                  type="button"
                  disabled={testingWebhook}
                  onClick={async () => {
                    setTestingWebhook(true);
                    try {
                      await apiClient.testWebhook(settings.webhook_url);
                      onToast('测试通知发送成功，请查收推送消息');
                    } catch (err) {
                      onToast(err instanceof Error ? err.message : '测试推送失败', 'error');
                    } finally {
                      setTestingWebhook(false);
                    }
                  }}
                  className="inline-flex shrink-0 items-center gap-1 rounded-lg border border-slate-200 bg-slate-50 px-3 py-2 text-xs font-medium text-slate-700 hover:bg-slate-100 disabled:opacity-50"
                >
                  <Bell className="h-3.5 w-3.5" />
                  {testingWebhook ? '发送中...' : '测试推送'}
                </button>
              </div>
              <p className="mt-1 text-[11px] text-slate-400">
                Server酱 Turbo / Server酱³ 支持填写完整推送 URL，或直接填写 SendKey（SCT... / sctp...）自动识别。
              </p>
            </div>
          </div>
        </div>

        <div className="mt-6 flex justify-end border-t border-slate-100 pt-4">
          <button
            onClick={handleSaveSettings}
            disabled={savingAll}
            className="inline-flex items-center gap-2 rounded-lg bg-indigo-600 px-5 py-2.5 text-xs font-semibold text-white shadow-xs hover:bg-indigo-700 disabled:opacity-50"
          >
            <Save className="h-4 w-4" />
            {savingAll ? '正在保存...' : '保存全部连接、隧道与同步设置'}
          </button>
        </div>
      </div>
    </div>
  );
};

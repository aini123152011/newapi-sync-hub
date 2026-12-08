/**
 * @file pages/DashboardPage.tsx
 * @description 总览监控台页面：展示上游实时余额预警、托管分组与渠道统计、定时任务倒计时、快捷 Dry-Run 预演与最近同步历史。
 */

import React, { useState } from 'react';
import {
  Activity,
  AlertCircle,
  Clock,
  Eye,
  FileSearch,
  Layers,
  Play,
  RefreshCw,
  Settings,
  Wallet,
} from 'lucide-react';
import { apiClient } from '../api/client';
import { DiffReportModal } from '../components/DiffReportModal';
import type { DashboardData, DiffReport } from '../types';

interface DashboardPageProps {
  /** 仪表盘核心数据 */
  data: DashboardData | null;
  /** 数据加载状态 */
  loading: boolean;
  /** 手动刷新数据回调 */
  onRefresh: () => void;
  /** 打开底部实时日志抽屉回调 */
  onOpenLogs: () => void;
  /** 跳转至指定导航页回调 */
  onNavigate: (tab: string) => void;
  /** 全局提示通知回调 */
  onToast: (msg: string, type?: 'success' | 'error') => void;
}

/** 总览监控台视图 */
export const DashboardPage: React.FC<DashboardPageProps> = ({
  data,
  loading,
  onRefresh,
  onOpenLogs,
  onNavigate,
  onToast,
}) => {
  const [previewLoading, setPreviewLoading] = useState(false);
  const [execLoading, setExecLoading] = useState(false);
  const [modalTitle, setModalTitle] = useState('');
  const [modalReport, setModalReport] = useState<DiffReport | null>(null);
  const [isPreviewModal, setIsPreviewModal] = useState(false);

  /** 执行零写入差异预演并打开对比弹窗 */
  const handlePreview = async () => {
    setPreviewLoading(true);
    onOpenLogs();
    try {
      const res = await apiClient.previewSync(false);
      setModalTitle(`同步变更预演 (Dry-Run #${res.run.id})`);
      setModalReport(res.report);
      setIsPreviewModal(true);
      onRefresh();
    } catch (err) {
      onToast(err instanceof Error ? err.message : '预演执行失败', 'error');
    } finally {
      setPreviewLoading(false);
    }
  };

  /** 启动正式同步与硬删除清理任务 */
  const handleExecute = async () => {
    setExecLoading(true);
    setModalReport(null);
    onOpenLogs();
    try {
      await apiClient.executeSync(false);
      onToast('后台正式同步已启动，请在底部实时日志面板查看进度');
      onRefresh();
    } catch (err) {
      onToast(err instanceof Error ? err.message : '启动同步失败', 'error');
    } finally {
      setExecLoading(false);
    }
  };

  /** 查看历史同步记录的详细 Diff 报表 */
  const handleViewRun = async (id: number) => {
    try {
      const res = await apiClient.getRunDetail(id);
      if (!res.report) {
        onToast('该记录未包含结构化 Diff 报表', 'error');
        return;
      }
      setModalTitle(`同步记录 #${id} 变更详情 (${res.run.trigger_source})`);
      setModalReport(res.report);
      setIsPreviewModal(false);
    } catch (err) {
      onToast(err instanceof Error ? err.message : '读取详情失败', 'error');
    }
  };

  const lowBalance =
    data && data.upstream_balance_warn > 0 && data.upstream_balance_usd < data.upstream_balance_warn;

  return (
    <div className="space-y-6">
      {/* 本地管理员凭据未配置引导横幅 */}
      {data && !data.local_auth_configured && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-300 bg-amber-50 px-5 py-3.5 text-xs text-amber-900">
          <div className="flex items-center gap-2.5">
            <AlertCircle className="h-5 w-5 shrink-0 text-amber-600" />
            <div>
              <span className="font-bold">尚未配置本地 New API 管理员密码或 PAT 令牌：</span>
              <span className="ml-1">
                上游发现与分组加价试算已就绪；首次执行同步前，请先前往「调度与系统设置」填写本地管理员凭据。
              </span>
            </div>
          </div>
          <button
            onClick={() => onNavigate('settings')}
            className="inline-flex items-center gap-1.5 rounded-lg bg-amber-600 px-3.5 py-1.5 font-semibold text-white hover:bg-amber-700"
          >
            <Settings className="h-3.5 w-3.5" />
            立即配置
          </button>
        </div>
      )}

      {/* 顶部快捷操作栏 */}
      <div className="flex flex-wrap items-center justify-between gap-4 rounded-xl border border-slate-200 bg-white p-5 shadow-xs">
        <div>
          <h2 className="text-base font-bold text-slate-900">声明式同步控制中心</h2>
          <p className="mt-0.5 text-xs text-slate-500">
            上游源：<span className="font-mono text-slate-700">{data?.upstream_url || '-'}</span> → 本地网关：
            <span className="ml-1 font-mono text-slate-700">{data?.local_url || '-'}</span>
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2.5">
          <button
            onClick={onRefresh}
            disabled={loading}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3.5 py-2 text-xs font-medium text-slate-700 hover:bg-slate-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            刷新状态
          </button>
          <button
            onClick={handlePreview}
            disabled={previewLoading || data?.is_running}
            className="inline-flex items-center gap-1.5 rounded-lg border border-indigo-200 bg-indigo-50 px-4 py-2 text-xs font-semibold text-indigo-700 hover:bg-indigo-100 disabled:opacity-50"
          >
            <FileSearch className={`h-3.5 w-3.5 ${previewLoading ? 'animate-pulse' : ''}`} />
            {previewLoading ? '正在预演...' : '预演变更 (Dry-Run)'}
          </button>
          <button
            onClick={handleExecute}
            disabled={execLoading || data?.is_running}
            className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-2 text-xs font-semibold text-white shadow-xs hover:bg-indigo-700 disabled:opacity-50"
          >
            <Play className="h-3.5 w-3.5" />
            {data?.is_running ? '同步运行中...' : '立即正式同步'}
          </button>
        </div>
      </div>

      {/* 4 张核心 KPI 指标卡片 */}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <div
          className={`rounded-xl border p-5 shadow-xs ${
            lowBalance ? 'border-rose-300 bg-rose-50/50' : 'border-slate-200 bg-white'
          }`}
        >
          <div className="flex items-center justify-between text-xs text-slate-500">
            <span>上游账户余额 ({data?.upstream_user || '未连接'})</span>
            <Wallet className={`h-4 w-4 ${lowBalance ? 'text-rose-500' : 'text-emerald-600'}`} />
          </div>
          <div className={`mt-2 text-2xl font-bold ${lowBalance ? 'text-rose-600' : 'text-slate-900'}`}>
            ${(data?.upstream_balance_usd ?? 0).toFixed(2)}
          </div>
          <div className="mt-1 text-xs text-slate-500">
            {lowBalance ? `低于预警线 $${data?.upstream_balance_warn}，请及时补充额度` : '上游鉴权与额度状态正常'}
          </div>
        </div>

        <div className="rounded-xl border border-slate-200 bg-white p-5 shadow-xs">
          <div className="flex items-center justify-between text-xs text-slate-500">
            <span>活跃分组 / 已发现分组</span>
            <Layers className="h-4 w-4 text-indigo-600" />
          </div>
          <div className="mt-2 text-2xl font-bold text-slate-900">
            {data?.active_groups_count ?? 0}{' '}
            <span className="text-sm font-normal text-slate-400">/ {data?.discovered_groups_count ?? 0}</span>
          </div>
          <div className="mt-1 text-xs text-slate-500">
            已托管本地 type=60 渠道：<strong>{data?.managed_channels_count ?? 0}</strong> 条
          </div>
        </div>

        <div className="rounded-xl border border-slate-200 bg-white p-5 shadow-xs">
          <div className="flex items-center justify-between text-xs text-slate-500">
            <span>全局默认加价系数</span>
            <Activity className="h-4 w-4 text-indigo-600" />
          </div>
          <div className="mt-2 text-2xl font-bold text-indigo-600">
            ×{(data?.global_group_multiplier ?? 1).toFixed(2)}
          </div>
          <div className="mt-1 text-xs text-slate-500">
            <button onClick={() => onNavigate('groups')} className="text-indigo-600 hover:underline">
              前往分组工作台单独定制各组倍率 →
            </button>
          </div>
        </div>

        <div className="rounded-xl border border-slate-200 bg-white p-5 shadow-xs">
          <div className="flex items-center justify-between text-xs text-slate-500">
            <span>自动定时同步</span>
            <Clock className="h-4 w-4 text-sky-600" />
          </div>
          <div className="mt-2 flex items-center gap-2">
            <span
              className={`rounded-full px-2.5 py-0.5 text-xs font-semibold ${
                data?.scheduler.enabled ? 'bg-emerald-100 text-emerald-700' : 'bg-slate-100 text-slate-600'
              }`}
            >
              {data?.scheduler.enabled ? '运行中' : '已暂停'}
            </span>
            <span className="font-mono text-sm font-bold text-slate-800">{data?.scheduler.cron_expr || '0 * * * *'}</span>
          </div>
          <div className="mt-1.5 truncate text-xs text-slate-500">
            下次执行：{data?.scheduler.future_runs?.[0] || '未启用'}
          </div>
        </div>
      </div>

      {/* 最近同步执行历史摘要表 */}
      <div className="rounded-xl border border-slate-200 bg-white shadow-xs">
        <div className="flex items-center justify-between border-b border-slate-100 px-5 py-4">
          <h3 className="text-sm font-bold text-slate-800">最近同步与预演记录</h3>
          <button onClick={() => onNavigate('audit')} className="text-xs font-medium text-indigo-600 hover:underline">
            查看全部审计与回滚快照 →
          </button>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead className="bg-slate-50 text-slate-500">
              <tr>
                <th className="px-4 py-2.5">ID</th>
                <th className="px-4 py-2.5">时间</th>
                <th className="px-4 py-2.5">类型</th>
                <th className="px-4 py-2.5">状态</th>
                <th className="px-4 py-2.5">分组 / 模型</th>
                <th className="px-4 py-2.5">上游令牌 (建/复/删)</th>
                <th className="px-4 py-2.5">本地渠道 (建/改/删)</th>
                <th className="px-4 py-2.5">删旧用户Key</th>
                <th className="px-4 py-2.5">性能状态桶</th>
                <th className="px-4 py-2.5">耗时</th>
                <th className="px-4 py-2.5">操作</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {!data?.recent_runs || data.recent_runs.length === 0 ? (
                <tr>
                  <td colSpan={11} className="py-10 text-center text-slate-400">
                    暂无执行记录，建议先执行一次「预演变更 (Dry-Run)」核对同步差异
                  </td>
                </tr>
              ) : (
                data.recent_runs.map((r) => (
                  <tr key={r.id} className="hover:bg-slate-50/80">
                    <td className="px-4 py-2.5 font-mono font-semibold text-slate-700">#{r.id}</td>
                    <td className="px-4 py-2.5 text-slate-600">{new Date(r.created_at).toLocaleString()}</td>
                    <td className="px-4 py-2.5">
                      <span className="rounded bg-slate-100 px-2 py-0.5 font-mono text-[11px] text-slate-700">
                        {r.trigger_source}
                      </span>
                    </td>
                    <td className="px-4 py-2.5">
                      {r.status === 'success' && (
                        <span className="rounded-full bg-emerald-100 px-2 py-0.5 text-[11px] font-medium text-emerald-700">
                          成功
                        </span>
                      )}
                      {r.status === 'running' && (
                        <span className="rounded-full bg-sky-100 px-2 py-0.5 text-[11px] font-medium text-sky-700">
                          执行中
                        </span>
                      )}
                      {(r.status === 'failed' || r.status === 'aborted_by_guard') && (
                        <span
                          className="rounded-full bg-rose-100 px-2 py-0.5 text-[11px] font-medium text-rose-700"
                          title={r.error_message}
                        >
                          {r.status === 'aborted_by_guard' ? '熔断保护' : '失败'}
                        </span>
                      )}
                    </td>
                    <td className="px-4 py-2.5 font-mono text-slate-700">
                      {r.synced_groups} / {r.synced_models}
                    </td>
                    <td className="px-4 py-2.5 font-mono">
                      <span className="text-emerald-600">+{r.added_up_tokens}</span> /{' '}
                      <span className="text-slate-600">{r.reused_up_tokens}</span> /{' '}
                      <span className="text-rose-600">-{r.deleted_up_tokens}</span>
                    </td>
                    <td className="px-4 py-2.5 font-mono">
                      <span className="text-emerald-600">+{r.created_channels}</span> /{' '}
                      <span className="text-indigo-600">{r.updated_channels}</span> /{' '}
                      <span className="text-rose-600">-{r.deleted_local_channels}</span>
                    </td>
                    <td className="px-4 py-2.5 font-mono text-rose-600">{r.deleted_local_tokens}</td>
                    <td className="px-4 py-2.5 font-mono text-emerald-600">{r.synced_perf_buckets || 0}</td>
                    <td className="px-4 py-2.5 font-mono text-slate-500">{r.duration_ms}ms</td>
                    <td className="px-4 py-2.5">
                      <button
                        onClick={() => handleViewRun(r.id)}
                        className="inline-flex items-center gap-1 text-indigo-600 hover:underline"
                      >
                        <Eye className="h-3.5 w-3.5" />
                        差异详情
                      </button>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* 结构化 Diff 详情弹窗 */}
      <DiffReportModal
        title={modalTitle}
        report={modalReport}
        isPreview={isPreviewModal}
        onClose={() => setModalReport(null)}
        onConfirmExecute={handleExecute}
      />
    </div>
  );
};

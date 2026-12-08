/**
 * @file pages/AuditSnapshotsPage.tsx
 * @description 同步历史审计与快照回滚页面：支持查看历次同步的结构化 Diff 报表，并可一键回滚至任意前置快照。
 */

import React, { useCallback, useEffect, useState } from 'react';
import { Eye, History, RefreshCw, RotateCcw } from 'lucide-react';
import { apiClient } from '../api/client';
import { DiffReportModal } from '../components/DiffReportModal';
import type { DiffReport, SnapshotItem, SyncRun } from '../types';

interface AuditSnapshotsPageProps {
  /** 全局提示通知回调 */
  onToast: (msg: string, type?: 'success' | 'error') => void;
  /** 打开底部实时日志面板回调 */
  onOpenLogs: () => void;
}

/** 同步审计与快照回滚页面 */
export const AuditSnapshotsPage: React.FC<AuditSnapshotsPageProps> = ({ onToast, onOpenLogs }) => {
  const [runs, setRuns] = useState<SyncRun[]>([]);
  const [snapshots, setSnapshots] = useState<SnapshotItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [modalTitle, setModalTitle] = useState('');
  const [modalReport, setModalReport] = useState<DiffReport | null>(null);

  /** 拉取运行历史与快照列表 */
  const loadData = useCallback(async () => {
    setLoading(true);
    try {
      const [rList, sList] = await Promise.all([apiClient.listRuns(), apiClient.listSnapshots()]);
      setRuns(rList || []);
      setSnapshots(sList || []);
    } catch (err) {
      onToast(err instanceof Error ? err.message : '加载审计记录失败', 'error');
    } finally {
      setLoading(false);
    }
  }, [onToast]);

  useEffect(() => {
    loadData();
  }, [loadData]);

  /** 打开指定运行记录的 Diff 报表弹窗 */
  const handleInspect = async (id: number) => {
    try {
      const res = await apiClient.getRunDetail(id);
      if (!res.report) {
        onToast('该记录无 Diff 报表数据', 'error');
        return;
      }
      setModalTitle(`记录 #${id} 结构化变更审计 (${res.run.trigger_source})`);
      setModalReport(res.report);
    } catch (err) {
      onToast(err instanceof Error ? err.message : '读取详情失败', 'error');
    }
  };

  /** 执行快照一键回滚 */
  const handleRollback = async (snap: SnapshotItem) => {
    const ok = window.confirm(`确认将本地 New API 的分组定义、分组倍率与全部模型定价回滚至快照 #${snap.id} (${snap.note}) 吗？`);
    if (!ok) return;
    onOpenLogs();
    try {
      await apiClient.rollbackSnapshot(snap.id);
      onToast(`已成功回滚至快照 #${snap.id}`);
      await loadData();
    } catch (err) {
      onToast(err instanceof Error ? err.message : '回滚失败', 'error');
    }
  };

  return (
    <div className="space-y-6">
      {/* 本地前置快照列表 */}
      <div className="rounded-xl border border-slate-200 bg-white shadow-xs">
        <div className="flex items-center justify-between border-b border-slate-100 px-5 py-4">
          <div className="flex items-center gap-2">
            <History className="h-4 w-4 text-indigo-600" />
            <h3 className="text-sm font-bold text-slate-900">变更前自动备份快照（最近 10 份，支持一键回滚定价与分组）</h3>
          </div>
          <button
            onClick={loadData}
            disabled={loading}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 px-3 py-1.5 text-xs text-slate-700 hover:bg-slate-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            刷新
          </button>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead className="bg-slate-50 text-slate-500">
              <tr>
                <th className="px-4 py-2.5">快照 ID</th>
                <th className="px-4 py-2.5">关联同步任务</th>
                <th className="px-4 py-2.5">备注说明</th>
                <th className="px-4 py-2.5">备份时间</th>
                <th className="px-4 py-2.5">操作</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {snapshots.length === 0 ? (
                <tr>
                  <td colSpan={5} className="py-8 text-center text-slate-400">
                    尚未产生正式写入快照（首次执行正式同步时将自动创建备份）
                  </td>
                </tr>
              ) : (
                snapshots.map((s) => (
                  <tr key={s.id} className="hover:bg-slate-50/70">
                    <td className="px-4 py-2.5 font-mono font-bold text-slate-800">#{s.id}</td>
                    <td className="px-4 py-2.5 font-mono text-slate-600">Run #{s.sync_run_id}</td>
                    <td className="px-4 py-2.5 text-slate-700">{s.note}</td>
                    <td className="px-4 py-2.5 text-slate-500">{new Date(s.created_at).toLocaleString()}</td>
                    <td className="px-4 py-2.5">
                      <button
                        onClick={() => handleRollback(s)}
                        className="inline-flex items-center gap-1 rounded border border-amber-300 bg-amber-50 px-2.5 py-1 font-medium text-amber-800 hover:bg-amber-100"
                      >
                        <RotateCcw className="h-3 w-3" />
                        回滚此快照
                      </button>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* 历史运行记录全表 */}
      <div className="rounded-xl border border-slate-200 bg-white shadow-xs">
        <div className="border-b border-slate-100 px-5 py-4">
          <h3 className="text-sm font-bold text-slate-900">历史同步与预演审计流水 (最近 50 条)</h3>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead className="bg-slate-50 text-slate-500">
              <tr>
                <th className="px-4 py-2.5">ID</th>
                <th className="px-4 py-2.5">时间</th>
                <th className="px-4 py-2.5">来源</th>
                <th className="px-4 py-2.5">状态</th>
                <th className="px-4 py-2.5">上游余额</th>
                <th className="px-4 py-2.5">上游Key (建/复/删)</th>
                <th className="px-4 py-2.5">本地渠道 (建/改/删)</th>
                <th className="px-4 py-2.5">删旧Key / 归位用户</th>
                <th className="px-4 py-2.5">说明 / 错误</th>
                <th className="px-4 py-2.5">详情</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {runs.length === 0 ? (
                <tr>
                  <td colSpan={10} className="py-10 text-center text-slate-400">
                    暂无历史记录
                  </td>
                </tr>
              ) : (
                runs.map((r) => (
                  <tr key={r.id} className="hover:bg-slate-50/70">
                    <td className="px-4 py-2.5 font-mono font-bold">#{r.id}</td>
                    <td className="px-4 py-2.5 text-slate-600">{new Date(r.created_at).toLocaleString()}</td>
                    <td className="px-4 py-2.5 font-mono">{r.trigger_source}</td>
                    <td className="px-4 py-2.5">
                      <span
                        className={`rounded-full px-2 py-0.5 text-[11px] font-medium ${
                          r.status === 'success'
                            ? 'bg-emerald-100 text-emerald-700'
                            : r.status === 'running'
                              ? 'bg-sky-100 text-sky-700'
                              : 'bg-rose-100 text-rose-700'
                        }`}
                      >
                        {r.status}
                      </span>
                    </td>
                    <td className="px-4 py-2.5 font-mono">${r.upstream_balance_usd.toFixed(2)}</td>
                    <td className="px-4 py-2.5 font-mono">
                      +{r.added_up_tokens} / {r.reused_up_tokens} / -{r.deleted_up_tokens}
                    </td>
                    <td className="px-4 py-2.5 font-mono">
                      +{r.created_channels} / {r.updated_channels} / -{r.deleted_local_channels}
                    </td>
                    <td className="px-4 py-2.5 font-mono">
                      -{r.deleted_local_tokens} / {r.normalized_users}人
                    </td>
                    <td className="max-w-xs truncate px-4 py-2.5 text-rose-600" title={r.error_message}>
                      {r.error_message || '-'}
                    </td>
                    <td className="px-4 py-2.5">
                      <button
                        onClick={() => handleInspect(r.id)}
                        className="inline-flex items-center gap-1 text-indigo-600 hover:underline"
                      >
                        <Eye className="h-3.5 w-3.5" />
                        查看
                      </button>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>

      <DiffReportModal title={modalTitle} report={modalReport} onClose={() => setModalReport(null)} />
    </div>
  );
};

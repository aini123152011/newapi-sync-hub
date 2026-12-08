/**
 * @file pages/ModelExplorerPage.tsx
 * @description 上游四维模型定价与近 24h 健康状态、延迟、吞吐 (TPS) 透视表：
 * 支持实时查看上游各模型的 24 小时逐小时健康绿条、成功率、平均延迟与输出吞吐，并可一键单独将分时指标同步写入目标站 perf_metrics 表。
 */

import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Activity, Gauge, RefreshCw, Search, Zap } from 'lucide-react';
import { apiClient } from '../api/client';
import type { PerfAggregate, PerfModelSummary, PricingModel } from '../types';

interface ModelExplorerPageProps {
  /** 全局提示通知回调 */
  onToast: (msg: string, type?: 'success' | 'error') => void;
  /** 打开实时同步日志面板回调 */
  onOpenLogs?: () => void;
}

/** 格式化毫秒延迟为可读字符串 */
function formatLatency(ms?: number): string {
  if (!ms || ms <= 0) return '-';
  if (ms >= 1000) return `${(ms / 1000).toFixed(1)}s`;
  return `${ms}ms`;
}

/** 模型四维定价与实时健康性能透视表页面 */
export const ModelExplorerPage: React.FC<ModelExplorerPageProps> = ({ onToast, onOpenLogs }) => {
  const [models, setModels] = useState<PricingModel[]>([]);
  const [groups, setGroups] = useState<string[]>([]);
  const [perfGlobal, setPerfGlobal] = useState<PerfAggregate | null>(null);
  const [perfByModel, setPerfByModel] = useState<Record<string, PerfModelSummary>>({});
  const [loading, setLoading] = useState(false);
  const [syncingPerf, setSyncingPerf] = useState(false);
  const [keyword, setKeyword] = useState('');
  const [selectedGroup, setSelectedGroup] = useState('');
  const [selectedEndpoint, setSelectedEndpoint] = useState('');

  /** 并发拉取上游全部模型四维定价及 24h 健康与吞吐指标 */
  const loadModels = useCallback(async () => {
    setLoading(true);
    try {
      const res = await apiClient.getModels();
      setModels(res.models || []);
      setGroups(Object.keys(res.usable_group || {}).sort());
      setPerfGlobal(res.perf_summary?.summary || null);
      const pmap: Record<string, PerfModelSummary> = {};
      (res.perf_summary?.models || []).forEach((pm) => {
        pmap[pm.model_name] = pm;
      });
      setPerfByModel(pmap);
    } catch (err) {
      onToast(err instanceof Error ? err.message : '拉取上游模型定价与状态失败', 'error');
    } finally {
      setLoading(false);
    }
  }, [onToast]);

  useEffect(() => {
    loadModels();
  }, [loadModels]);

  /** 触发独立的模型健康状态、TTFT、延迟与吞吐指标快速回写 */
  const handleSyncPerfNow = async () => {
    setSyncingPerf(true);
    onOpenLogs?.();
    try {
      await apiClient.syncPerfOnly();
      onToast('已启动上游 24h 模型状态、延迟与吞吐回写任务，目标站前台将立即展示监控绿条');
    } catch (err) {
      onToast(err instanceof Error ? err.message : '启动性能同步失败', 'error');
    } finally {
      setSyncingPerf(false);
    }
  };

  /** 提取全部协议类型标签供下拉筛选 */
  const allEndpoints = useMemo(() => {
    const s = new Set<string>();
    models.forEach((m) => (m.supported_endpoint_types || []).forEach((ep) => s.add(ep)));
    return Array.from(s).sort();
  }, [models]);

  /** 多条件过滤后的模型列表 */
  const filtered = useMemo(() => {
    return models.filter((m) => {
      if (selectedGroup && !(m.enable_groups || []).includes(selectedGroup)) return false;
      if (selectedEndpoint && !(m.supported_endpoint_types || []).includes(selectedEndpoint)) return false;
      if (!keyword.trim()) return true;
      return m.model_name.toLowerCase().includes(keyword.trim().toLowerCase());
    });
  }, [models, selectedGroup, selectedEndpoint, keyword]);

  return (
    <div className="space-y-5">
      {/* 上游全站 24h 实时健康、延迟与吞吐概览条 */}
      <div className="flex flex-wrap items-center justify-between gap-4 rounded-xl border border-indigo-100 bg-gradient-to-r from-indigo-50/80 via-white to-emerald-50/60 px-5 py-4 shadow-xs">
        <div className="flex flex-wrap items-center gap-6 text-xs">
          <div className="flex items-center gap-2">
            <Activity className="h-4 w-4 text-emerald-600" />
            <span className="text-slate-500">上游 24h 综合可用率：</span>
            <span className="font-mono text-sm font-bold text-emerald-700">
              {perfGlobal ? `${perfGlobal.success_rate.toFixed(2)}%` : '-'}
            </span>
          </div>
          <div className="flex items-center gap-2">
            <Gauge className="h-4 w-4 text-indigo-600" />
            <span className="text-slate-500">平均响应总耗时：</span>
            <span className="font-mono text-sm font-bold text-slate-800">
              {perfGlobal ? formatLatency(perfGlobal.avg_latency_ms) : '-'}
            </span>
          </div>
          <div className="flex items-center gap-2">
            <Zap className="h-4 w-4 text-amber-500" />
            <span className="text-slate-500">平均输出吞吐：</span>
            <span className="font-mono text-sm font-bold text-indigo-700">
              {perfGlobal ? `${perfGlobal.avg_tps.toFixed(1)} TPS` : '-'}
            </span>
          </div>
        </div>

        <button
          onClick={handleSyncPerfNow}
          disabled={syncingPerf}
          className="inline-flex items-center gap-1.5 rounded-lg bg-emerald-600 px-3.5 py-2 text-xs font-semibold text-white shadow-xs hover:bg-emerald-700 disabled:opacity-50"
        >
          <Zap className="h-3.5 w-3.5" />
          {syncingPerf ? '同步中...' : '一键同步状态/延迟/吞吐至目标站'}
        </button>
      </div>

      {/* 顶部检索与筛选栏 */}
      <div className="flex flex-wrap items-center justify-between gap-4 rounded-xl border border-slate-200 bg-white p-5 shadow-xs">
        <div>
          <h2 className="text-base font-bold text-slate-900">上游模型四维定价与实时健康透视表 ({filtered.length})</h2>
          <p className="mt-0.5 text-xs text-slate-500">
            换算基准：倍率 1.0 = 输入 $2.00 / 1M Tokens；输出单价 = 输入单价 × 补全倍率。健康绿条对应上游近 24 小时逐小时采样成功率。
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2.5">
          <div className="relative">
            <Search className="pointer-events-none absolute top-2 left-2.5 h-3.5 w-3.5 text-slate-400" />
            <input
              type="text"
              value={keyword}
              onChange={(e) => setKeyword(e.target.value)}
              placeholder="搜索模型名称..."
              className="w-48 rounded-lg border border-slate-200 py-1.5 pr-3 pl-8 text-xs focus:border-indigo-500 focus:outline-none"
            />
          </div>

          <select
            value={selectedGroup}
            onChange={(e) => setSelectedGroup(e.target.value)}
            className="rounded-lg border border-slate-200 bg-white px-2.5 py-1.5 text-xs text-slate-700"
          >
            <option value="">全部分组</option>
            {groups.map((g) => (
              <option key={g} value={g}>
                分组: {g}
              </option>
            ))}
          </select>

          <select
            value={selectedEndpoint}
            onChange={(e) => setSelectedEndpoint(e.target.value)}
            className="rounded-lg border border-slate-200 bg-white px-2.5 py-1.5 text-xs text-slate-700"
          >
            <option value="">全部协议端点</option>
            {allEndpoints.map((ep) => (
              <option key={ep} value={ep}>
                协议: {ep}
              </option>
            ))}
          </select>

          <button
            onClick={loadModels}
            disabled={loading}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            刷新
          </button>
        </div>
      </div>

      {/* 模型四维定价与实时性能明细表 */}
      <div className="overflow-hidden rounded-xl border border-slate-200 bg-white shadow-xs">
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead className="bg-slate-50 text-slate-600">
              <tr>
                <th className="px-4 py-3">模型名称</th>
                <th className="px-4 py-3">24h 健康状态 / 成功率</th>
                <th className="px-4 py-3">延迟 / 吞吐 (TPS)</th>
                <th className="px-4 py-3">计费模式</th>
                <th className="px-4 py-3">输入倍率 (基准单价)</th>
                <th className="px-4 py-3">补全 / 缓存倍率</th>
                <th className="px-4 py-3">所属分组 & 协议</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {loading ? (
                <tr>
                  <td colSpan={7} className="py-12 text-center text-slate-400">
                    正在加载模型定价与实时状态数据...
                  </td>
                </tr>
              ) : filtered.length === 0 ? (
                <tr>
                  <td colSpan={7} className="py-12 text-center text-slate-400">
                    暂无符合筛选条件的模型
                  </td>
                </tr>
              ) : (
                filtered.map((m) => {
                  const inUSD = m.model_ratio * 2;
                  const outUSD = inUSD * (m.completion_ratio || 1);
                  const perf = perfByModel[m.model_name];
                  const series = perf?.recent_success_series || [];

                  return (
                    <tr key={m.model_name} className="hover:bg-slate-50/70">
                      <td className="px-4 py-2.5 font-mono font-bold text-slate-900">{m.model_name}</td>

                      {/* 24格迷你逐小时健康状态条 */}
                      <td className="px-4 py-2.5">
                        {perf ? (
                          <div>
                            <div className="flex items-center gap-2">
                              <span
                                className={`font-mono font-bold ${
                                  perf.success_rate >= 95
                                    ? 'text-emerald-600'
                                    : perf.success_rate >= 80
                                      ? 'text-amber-600'
                                      : 'text-rose-600'
                                }`}
                              >
                                {perf.success_rate.toFixed(1)}%
                              </span>
                              <div className="flex items-center gap-[2px]">
                                {series.slice(-24).map((pt) => {
                                  const barColor =
                                    pt.success_rate >= 95
                                      ? 'bg-emerald-500'
                                      : pt.success_rate >= 75
                                        ? 'bg-amber-400'
                                        : 'bg-rose-500';
                                  return (
                                    <span
                                      key={pt.ts}
                                      title={`${new Date(pt.ts * 1000).toLocaleString()} 成功率: ${pt.success_rate.toFixed(1)}%`}
                                      className={`inline-block h-3.5 w-1 rounded-[1px] ${barColor}`}
                                    />
                                  );
                                })}
                              </div>
                            </div>
                          </div>
                        ) : (
                          <span className="text-slate-300">近期无调用采样</span>
                        )}
                      </td>

                      {/* 平均延迟与吞吐 TPS */}
                      <td className="px-4 py-2.5 font-mono">
                        {perf ? (
                          <div className="space-y-0.5">
                            <div className="text-slate-700">{formatLatency(perf.avg_latency_ms)}</div>
                            <div className="text-[11px] font-semibold text-indigo-600">
                              {perf.avg_tps > 0 ? `${perf.avg_tps.toFixed(1)} tok/s` : '-'}
                            </div>
                          </div>
                        ) : (
                          <span className="text-slate-300">-</span>
                        )}
                      </td>

                      <td className="px-4 py-2.5">
                        {m.quota_type === 1 ? (
                          <span className="rounded bg-amber-100 px-2 py-0.5 text-[11px] font-medium text-amber-800">
                            按次
                          </span>
                        ) : (
                          <span className="rounded bg-sky-100 px-2 py-0.5 text-[11px] font-medium text-sky-800">
                            按量
                          </span>
                        )}
                      </td>

                      <td className="px-4 py-2.5 font-mono">
                        {m.quota_type === 1 ? (
                          <span className="font-bold text-amber-700">${m.model_price} / 次</span>
                        ) : (
                          <div>
                            <span className="font-semibold text-slate-800">{m.model_ratio}</span>
                            <span className="ml-1 text-[11px] text-slate-400">(${inUSD.toFixed(2)}/1M)</span>
                          </div>
                        )}
                      </td>

                      <td className="px-4 py-2.5 font-mono">
                        {m.quota_type === 1 ? (
                          <span className="text-slate-400">-</span>
                        ) : (
                          <div className="space-y-0.5">
                            <div>
                              <span className="text-slate-700">补 ×{m.completion_ratio || 1}</span>
                              <span className="ml-1 text-[11px] text-slate-400">(${outUSD.toFixed(2)})</span>
                            </div>
                            {m.cache_ratio !== undefined && (
                              <div className="text-[11px] text-emerald-700">缓 ×{m.cache_ratio}</div>
                            )}
                          </div>
                        )}
                      </td>

                      <td className="px-4 py-2.5">
                        <div className="flex flex-wrap gap-1">
                          {(m.enable_groups || []).map((g) => (
                            <span key={g} className="rounded bg-indigo-50 px-1.5 py-0.5 font-mono text-[11px] text-indigo-700">
                              {g}
                            </span>
                          ))}
                          {(m.supported_endpoint_types || []).map((ep) => (
                            <span key={ep} className="rounded bg-slate-100 px-1.5 py-0.5 font-mono text-[10px] text-slate-500">
                              {ep}
                            </span>
                          ))}
                        </div>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
};

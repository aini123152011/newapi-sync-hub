/**
 * @file pages/GroupStudioPage.tsx
 * @description 分组与加价策略工作台：支持设置全局默认加价乘数，并对每个上游分组独立配置（跟随全局/独立乘数/锁定固定倍率）、启用开关、自定义说明与自动路由权重，实时试算利润率与防倒挂告警。
 */

import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  Play,
  RefreshCw,
  Save,
  Search,
} from 'lucide-react';
import { apiClient } from '../api/client';
import type { GroupStudioItem } from '../types';

interface GroupStudioPageProps {
  /** 全局消息提示回调 */
  onToast: (msg: string, type?: 'success' | 'error') => void;
  /** 打开实时同步日志抽屉回调 */
  onOpenLogs: () => void;
}

/** 前端本地即时试算分组生效倍率 */
function calcLocalRatio(upRatio: number, globalMul: number, item: GroupStudioItem): number {
  const base = upRatio > 0 ? upRatio : 1;
  const gMul = globalMul > 0 ? globalMul : 1;
  let val = base * gMul;
  if (item.pricing_mode === 'multiplier') {
    val = base * (item.custom_multiplier > 0 ? item.custom_multiplier : 1);
  } else if (item.pricing_mode === 'fixed') {
    val = item.fixed_ratio > 0 ? item.fixed_ratio : base;
  }
  return Math.round(val * 10000) / 10000;
}

/** 分组与加价工作台页面 */
export const GroupStudioPage: React.FC<GroupStudioPageProps> = ({ onToast, onOpenLogs }) => {
  const [globalMul, setGlobalMul] = useState<number>(1.0);
  const [items, setItems] = useState<GroupStudioItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [keyword, setKeyword] = useState('');
  const [hideEmpty, setHideEmpty] = useState(true);
  const [expandedGroup, setExpandedGroup] = useState<string | null>(null);

  /** 拉取上游最新分组与本地策略合并数据 */
  const loadGroups = useCallback(async () => {
    setLoading(true);
    try {
      const res = await apiClient.getGroups();
      setGlobalMul(res.global_group_multiplier || 1.0);
      setItems(res.items || []);
    } catch (err) {
      onToast(err instanceof Error ? err.message : '拉取上游分组失败', 'error');
    } finally {
      setLoading(false);
    }
  }, [onToast]);

  useEffect(() => {
    loadGroups();
  }, [loadGroups]);

  /** 修改单行分组策略字段 */
  const updateRow = (groupName: string, patch: Partial<GroupStudioItem>) => {
    setItems((prev) => prev.map((it) => (it.group_name === groupName ? { ...it, ...patch } : it)));
  };

  /** 保存全局默认乘数与全部单分组策略 */
  const handleSave = async (andExecuteSync = false) => {
    setSaving(true);
    try {
      await apiClient.saveGroupsBatch(globalMul, items);
      onToast('分组与加价策略已保存');
      if (andExecuteSync) {
        onOpenLogs();
        await apiClient.executeSync(false);
        onToast('已启动后台同步，正在将最新分组与加价推送至本地 New API');
      } else {
        await loadGroups();
      }
    } catch (err) {
      onToast(err instanceof Error ? err.message : '保存失败', 'error');
    } finally {
      setSaving(false);
    }
  };

  /** 根据关键字与空模型开关过滤展示列表 */
  const filteredItems = useMemo(() => {
    return items.filter((it) => {
      if (hideEmpty && !it.has_models) return false;
      if (!keyword.trim()) return true;
      const kw = keyword.trim().toLowerCase();
      return (
        it.group_name.toLowerCase().includes(kw) ||
        it.upstream_desc.toLowerCase().includes(kw) ||
        it.custom_description.toLowerCase().includes(kw) ||
        it.models.some((m) => m.toLowerCase().includes(kw))
      );
    });
  }, [items, hideEmpty, keyword]);

  return (
    <div className="space-y-5">
      {/* 顶部全局加价控制栏 */}
      <div className="rounded-xl border border-slate-200 bg-white p-5 shadow-xs">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div>
            <h2 className="text-base font-bold text-slate-900">多级加价与分组同步工作台</h2>
            <p className="mt-0.5 text-xs text-slate-500">
              模型基础倍率 1:1 锚定上游，通过「全局默认加价乘数 + 单分组独立覆盖」控制利润，上游调价后无需重设模型价格。
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2.5">
            <button
              onClick={loadGroups}
              disabled={loading}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3.5 py-2 text-xs font-medium text-slate-700 hover:bg-slate-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
              从上游刷新分组
            </button>
            <button
              onClick={() => handleSave(false)}
              disabled={saving}
              className="inline-flex items-center gap-1.5 rounded-lg border border-indigo-200 bg-indigo-50 px-4 py-2 text-xs font-semibold text-indigo-700 hover:bg-indigo-100 disabled:opacity-50"
            >
              <Save className="h-3.5 w-3.5" />
              保存策略
            </button>
            <button
              onClick={() => handleSave(true)}
              disabled={saving}
              className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-2 text-xs font-semibold text-white shadow-xs hover:bg-indigo-700 disabled:opacity-50"
            >
              <Play className="h-3.5 w-3.5" />
              保存并立即同步
            </button>
          </div>
        </div>

        {/* 全局乘数快捷调节与搜索过滤 */}
        <div className="mt-4 flex flex-wrap items-center justify-between gap-4 border-t border-slate-100 pt-4">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs font-semibold text-slate-700">全局默认加价乘数：</span>
            <input
              type="number"
              step="0.05"
              min="0.01"
              value={globalMul}
              onChange={(e) => setGlobalMul(parseFloat(e.target.value) || 1)}
              className="w-24 rounded-lg border border-slate-300 px-2.5 py-1.5 font-mono text-xs font-bold text-indigo-700 focus:border-indigo-500 focus:outline-none"
            />
            {[
              { label: '1.0x 原价', val: 1.0 },
              { label: '1.1x (+10%)', val: 1.1 },
              { label: '1.2x (+20%)', val: 1.2 },
              { label: '1.3x (+30%)', val: 1.3 },
              { label: '1.5x (+50%)', val: 1.5 },
            ].map((p) => (
              <button
                key={p.val}
                type="button"
                onClick={() => setGlobalMul(p.val)}
                className={`rounded-md px-2.5 py-1 text-xs font-medium transition ${
                  Math.abs(globalMul - p.val) < 1e-4
                    ? 'bg-indigo-600 text-white'
                    : 'bg-slate-100 text-slate-600 hover:bg-slate-200'
                }`}
              >
                {p.label}
              </button>
            ))}
          </div>

          <div className="flex flex-wrap items-center gap-3">
            <label className="inline-flex cursor-pointer items-center gap-1.5 text-xs text-slate-600">
              <input
                type="checkbox"
                checked={hideEmpty}
                onChange={(e) => setHideEmpty(e.target.checked)}
                className="rounded border-slate-300 text-indigo-600"
              />
              隐藏上游 0 模型空分组
            </label>
            <div className="relative">
              <Search className="pointer-events-none absolute top-2 left-2.5 h-3.5 w-3.5 text-slate-400" />
              <input
                type="text"
                value={keyword}
                onChange={(e) => setKeyword(e.target.value)}
                placeholder="搜索分组或模型名称..."
                className="w-52 rounded-lg border border-slate-200 py-1.5 pr-3 pl-8 text-xs focus:border-indigo-500 focus:outline-none"
              />
            </div>
          </div>
        </div>
      </div>

      {/* 单分组加价策略明细表格 */}
      <div className="overflow-hidden rounded-xl border border-slate-200 bg-white shadow-xs">
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead className="bg-slate-50 text-slate-600">
              <tr>
                <th className="px-3.5 py-3">同步开关</th>
                <th className="px-3.5 py-3">分组名称 / 模型</th>
                <th className="px-3.5 py-3">展示说明（可自定义覆盖）</th>
                <th className="px-3.5 py-3">上游原倍率</th>
                <th className="px-3.5 py-3">计费加价模式</th>
                <th className="px-3.5 py-3">独立参数值</th>
                <th className="px-3.5 py-3">本地生效倍率 / 毛利</th>
                <th className="px-3.5 py-3">Auto路由</th>
                <th className="px-3.5 py-3">绑定资源状态</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {loading ? (
                <tr>
                  <td colSpan={9} className="py-14 text-center text-slate-400">
                    正在连接上游拉取最新分组与定价数据...
                  </td>
                </tr>
              ) : filteredItems.length === 0 ? (
                <tr>
                  <td colSpan={9} className="py-14 text-center text-slate-400">
                    未找到匹配的分组
                  </td>
                </tr>
              ) : (
                filteredItems.map((it) => {
                  const eff = calcLocalRatio(it.upstream_ratio, globalMul, it);
                  const margin =
                    it.upstream_ratio > 0
                      ? Math.round(((eff - it.upstream_ratio) / it.upstream_ratio) * 10000) / 100
                      : 0;
                  const inverted = eff + 1e-9 < it.upstream_ratio;
                  const isExpanded = expandedGroup === it.group_name;

                  return (
                    <React.Fragment key={it.group_name}>
                      <tr className={`hover:bg-slate-50/70 ${!it.enabled ? 'opacity-55' : ''}`}>
                        {/* 启用同步开关 */}
                        <td className="px-3.5 py-3">
                          <input
                            type="checkbox"
                            checked={it.enabled}
                            onChange={(e) => updateRow(it.group_name, { enabled: e.target.checked })}
                            className="h-4 w-4 cursor-pointer rounded border-slate-300 text-indigo-600"
                          />
                        </td>

                        {/* 分组名称与模型展开触发器 */}
                        <td className="px-3.5 py-3">
                          <button
                            type="button"
                            onClick={() => setExpandedGroup(isExpanded ? null : it.group_name)}
                            className="inline-flex items-center gap-1 font-mono font-bold text-slate-900 hover:text-indigo-600"
                          >
                            {isExpanded ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
                            {it.group_name}
                          </button>
                          <div className="mt-0.5 pl-4 text-[11px] text-slate-500">
                            {it.model_count > 0 ? `${it.model_count} 个模型` : '0 模型（不同步）'}
                          </div>
                          {it.custom_base_url && (
                            <div
                              className="mt-0.5 pl-4 font-mono text-[10px] font-semibold text-emerald-700"
                              title={`独立上游直连地址: ${it.custom_base_url}`}
                            >
                              直连: {it.custom_base_url.replace(/^https?:\/\//, '')}
                            </div>
                          )}
                        </td>

                        {/* 自定义说明输入框 */}
                        <td className="px-3.5 py-3">
                          <input
                            type="text"
                            value={it.custom_description}
                            onChange={(e) => updateRow(it.group_name, { custom_description: e.target.value })}
                            placeholder={it.upstream_desc || it.group_name}
                            className="w-44 rounded border border-slate-200 px-2 py-1 text-xs text-slate-700 placeholder:text-slate-400 focus:border-indigo-500 focus:outline-none"
                          />
                        </td>

                        {/* 上游原始倍率 */}
                        <td className="px-3.5 py-3 font-mono font-semibold text-slate-700">{it.upstream_ratio}</td>

                        {/* 三种加价模式选择器 */}
                        <td className="px-3.5 py-3">
                          <select
                            value={it.pricing_mode}
                            onChange={(e) =>
                              updateRow(it.group_name, {
                                pricing_mode: e.target.value as GroupStudioItem['pricing_mode'],
                              })
                            }
                            className="rounded border border-slate-200 bg-white px-2 py-1 text-xs font-medium text-slate-700 focus:border-indigo-500 focus:outline-none"
                          >
                            <option value="inherit">跟随全局 (×{globalMul})</option>
                            <option value="multiplier">分组独立乘数</option>
                            <option value="fixed">锁定固定倍率</option>
                          </select>
                        </td>

                        {/* 独立参数数值框 */}
                        <td className="px-3.5 py-3">
                          {it.pricing_mode === 'inherit' && (
                            <span className="font-mono text-slate-400">×{globalMul}</span>
                          )}
                          {it.pricing_mode === 'multiplier' && (
                            <div className="inline-flex items-center gap-1">
                              <span className="text-slate-400">×</span>
                              <input
                                type="number"
                                step="0.05"
                                min="0.01"
                                value={it.custom_multiplier}
                                onChange={(e) =>
                                  updateRow(it.group_name, { custom_multiplier: parseFloat(e.target.value) || 1 })
                                }
                                className="w-20 rounded border border-indigo-300 px-2 py-1 font-mono text-xs font-semibold text-indigo-700 focus:outline-none"
                              />
                            </div>
                          )}
                          {it.pricing_mode === 'fixed' && (
                            <div className="inline-flex items-center gap-1">
                              <span className="text-slate-400">=</span>
                              <input
                                type="number"
                                step="0.05"
                                min="0.0001"
                                value={it.fixed_ratio}
                                onChange={(e) =>
                                  updateRow(it.group_name, { fixed_ratio: parseFloat(e.target.value) || 0.1 })
                                }
                                className="w-20 rounded border border-amber-300 px-2 py-1 font-mono text-xs font-semibold text-amber-800 focus:outline-none"
                              />
                            </div>
                          )}
                        </td>

                        {/* 实时试算生效倍率与防倒挂提示 */}
                        <td className="px-3.5 py-3">
                          <div className="flex items-center gap-2">
                            <span
                              className={`font-mono text-sm font-bold ${
                                inverted ? 'text-rose-600' : 'text-indigo-700'
                              }`}
                            >
                              {eff}
                            </span>
                            <span
                              className={`rounded px-1.5 py-0.5 text-[11px] font-semibold ${
                                inverted
                                  ? 'bg-rose-100 text-rose-700'
                                  : margin > 0
                                    ? 'bg-emerald-100 text-emerald-700'
                                    : 'bg-slate-100 text-slate-600'
                              }`}
                            >
                              {margin >= 0 ? `+${margin}%` : `${margin}%`}
                            </span>
                            {inverted && (
                              <span title="本地倍率低于上游原价，将产生倒挂亏损！">
                                <AlertTriangle className="h-4 w-4 text-rose-500" />
                              </span>
                            )}
                          </div>
                        </td>

                        {/* AutoGroups 开关与排序 */}
                        <td className="px-3.5 py-3">
                          <div className="flex items-center gap-1.5">
                            <input
                              type="checkbox"
                              checked={it.in_auto_groups}
                              onChange={(e) => updateRow(it.group_name, { in_auto_groups: e.target.checked })}
                              className="rounded border-slate-300 text-indigo-600"
                              title="加入本地 AutoGroups 自动降级链"
                            />
                            {it.in_auto_groups && (
                              <input
                                type="number"
                                value={it.auto_group_priority}
                                onChange={(e) =>
                                  updateRow(it.group_name, { auto_group_priority: parseInt(e.target.value, 10) || 100 })
                                }
                                className="w-14 rounded border border-slate-200 px-1.5 py-0.5 font-mono text-[11px]"
                                title="优先级权重（越小越优先）"
                              />
                            )}
                          </div>
                        </td>

                        {/* 上游 Token 与本地渠道绑定摘要 */}
                        <td className="px-3.5 py-3 text-[11px] text-slate-500">
                          {it.local_channel_id > 0 ? (
                            <div>
                              <span className="font-semibold text-emerald-700">渠道 #{it.local_channel_id}</span>
                              <div className="font-mono text-slate-400">{it.upstream_key_masked || `Tok#${it.upstream_token_id}`}</div>
                            </div>
                          ) : (
                            <span className="text-slate-400">待首次同步绑定</span>
                          )}
                        </td>
                      </tr>

                      {/* 展开行：查看该分组包含的模型清单与模型过滤黑名单配置 */}
                      {isExpanded && (
                        <tr className="bg-slate-50/90">
                          <td colSpan={9} className="px-6 py-3.5">
                            <div className="flex flex-wrap items-center justify-between gap-3">
                              <div className="text-xs font-semibold text-slate-700">
                                分组 [{it.group_name}] 下的可用模型 ({it.models.length})：
                              </div>
                              <div className="flex flex-wrap items-center gap-3 text-xs">
                                <div className="flex items-center gap-1.5">
                                  <span className="font-medium text-slate-600">独立上游地址覆盖（防 524 直连）：</span>
                                  <input
                                    type="text"
                                    value={it.custom_base_url || ''}
                                    onChange={(e) => updateRow(it.group_name, { custom_base_url: e.target.value })}
                                    placeholder="留空走全局，例如 https://image.upstream.example.com"
                                    className="w-64 rounded border border-emerald-300 bg-white px-2.5 py-1 font-mono text-xs text-emerald-800 placeholder:text-slate-400 focus:border-emerald-500 focus:outline-none"
                                  />
                                </div>
                                <div className="flex items-center gap-1.5">
                                  <span className="text-slate-500">模型过滤黑名单：</span>
                                  <input
                                    type="text"
                                    value={it.model_blacklist_glob}
                                    onChange={(e) => updateRow(it.group_name, { model_blacklist_glob: e.target.value })}
                                    placeholder="例如: *-test*, *preview*"
                                    className="w-44 rounded border border-slate-200 bg-white px-2.5 py-1 font-mono text-xs"
                                  />
                                </div>
                              </div>
                            </div>
                            <div className="mt-2.5 flex flex-wrap gap-1.5">
                              {it.models.length === 0 ? (
                                <span className="text-xs text-slate-400">该分组当前没有可用模型</span>
                              ) : (
                                it.models.map((m) => (
                                  <span
                                    key={m}
                                    className="rounded border border-slate-200 bg-white px-2 py-0.5 font-mono text-[11px] text-slate-700"
                                  >
                                    {m}
                                  </span>
                                ))
                              )}
                            </div>
                          </td>
                        </tr>
                      )}
                    </React.Fragment>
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

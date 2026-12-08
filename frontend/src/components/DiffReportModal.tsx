/**
 * @file components/DiffReportModal.tsx
 * @description 结构化同步差异（Dry-Run 预演 / 历史审计）弹窗组件，直观展示分组倍率变更、上下游硬删除与新建资源清单。
 */

import React from 'react';
import { AlertTriangle, CheckCircle2, KeyRound, Layers, Play, Server, Trash2, X } from 'lucide-react';
import type { DiffReport, ResourceActionItem } from '../types';

interface DiffReportModalProps {
  /** 弹窗标题 */
  title: string;
  /** 差异报表对象（为 null 时隐藏弹窗） */
  report: DiffReport | null;
  /** 是否为预演模式（预演模式下展示「确认并立即执行同步」快捷按钮） */
  isPreview?: boolean;
  /** 关闭弹窗回调 */
  onClose: () => void;
  /** 在预演弹窗中确认正式执行同步回调 */
  onConfirmExecute?: () => void;
}

/** 资源动作列表子卡片 */
const ActionListCard: React.FC<{
  title: string;
  badgeColor: string;
  items: ResourceActionItem[];
  emptyText: string;
}> = ({ title, badgeColor, items, emptyText }) => (
  <div className="rounded-lg border border-slate-200 bg-slate-50/70 p-3.5">
    <div className="mb-2 flex items-center justify-between">
      <span className="text-xs font-semibold text-slate-700">{title}</span>
      <span className={`rounded-full px-2 py-0.5 text-xs font-bold ${badgeColor}`}>{items?.length || 0}</span>
    </div>
    {!items || items.length === 0 ? (
      <div className="text-xs text-slate-400">{emptyText}</div>
    ) : (
      <ul className="max-h-36 space-y-1.5 overflow-y-auto text-xs">
        {items.map((it, idx) => (
          <li key={idx} className="rounded border border-slate-200/80 bg-white px-2.5 py-1.5">
            <div className="flex items-center justify-between font-medium text-slate-800">
              <span>
                {it.id ? `#${it.id} ` : ''}
                {it.name}
              </span>
              {it.group && <span className="rounded bg-slate-100 px-1.5 py-0.5 text-[11px] text-slate-600">{it.group}</span>}
            </div>
            <div className="mt-0.5 text-[11px] text-slate-500">{it.reason}</div>
          </li>
        ))}
      </ul>
    )}
  </div>
);

/** 结构化同步差异报表弹窗 */
export const DiffReportModal: React.FC<DiffReportModalProps> = ({
  title,
  report,
  isPreview = false,
  onClose,
  onConfirmExecute,
}) => {
  if (!report) return null;

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/50 p-4 backdrop-blur-xs">
      <div className="flex max-h-[88vh] w-full max-w-5xl flex-col overflow-hidden rounded-xl bg-white shadow-2xl">
        {/* 头部 */}
        <div className="flex items-center justify-between border-b border-slate-200 px-6 py-4">
          <div>
            <h3 className="text-base font-bold text-slate-900">{title}</h3>
            <p className="mt-0.5 text-xs text-slate-500">
              上游账号：{report.upstream_user}（余额 ${report.upstream_balance_usd.toFixed(2)}） | 有效分组{' '}
              {report.active_group_count} 个 | 覆盖模型 {report.total_model_count} 个
            </p>
          </div>
          <button onClick={onClose} className="rounded-lg p-1.5 text-slate-400 hover:bg-slate-100 hover:text-slate-700">
            <X className="h-5 w-5" />
          </button>
        </div>

        {/* 主体滚动区 */}
        <div className="space-y-5 overflow-y-auto p-6">
          {/* 价格风险与倒挂告警区 */}
          {report.price_warnings && report.price_warnings.length > 0 && (
            <div className="rounded-lg border border-amber-200 bg-amber-50 p-3.5 text-xs text-amber-900">
              <div className="mb-1.5 flex items-center gap-1.5 font-semibold">
                <AlertTriangle className="h-4 w-4 text-amber-600" />
                检测到 {report.price_warnings.length} 项定价告警，请核对：
              </div>
              <ul className="list-inside list-disc space-y-0.5 text-amber-800">
                {report.price_warnings.map((w, i) => (
                  <li key={i}>{w}</li>
                ))}
              </ul>
            </div>
          )}

          {/* 即将移除的旧分组提示 */}
          {report.removed_local_groups && report.removed_local_groups.length > 0 && (
            <div className="rounded-lg border border-rose-200 bg-rose-50/70 px-4 py-3 text-xs text-rose-900">
              <span className="font-semibold">即将从本地彻底移除的旧分组（{report.removed_local_groups.length} 个）：</span>
              <span className="ml-2 inline-flex flex-wrap gap-1.5">
                {report.removed_local_groups.map((g) => (
                  <span key={g} className="rounded bg-rose-100 px-2 py-0.5 font-mono text-rose-700 line-through">
                    {g}
                  </span>
                ))}
              </span>
            </div>
          )}

          {/* 上游 API Key 变更三栏 */}
          <div>
            <h4 className="mb-2.5 flex items-center gap-1.5 text-sm font-semibold text-slate-800">
              <KeyRound className="h-4 w-4 text-indigo-600" />
              上游 API Key 对齐与硬删除明细
            </h4>
            <div className="grid grid-cols-1 gap-3 md:grid-cols-3">
              <ActionListCard
                title="自动新建上游令牌"
                badgeColor="bg-emerald-100 text-emerald-700"
                items={report.upstream_tokens_to_create || []}
                emptyText="无需新建上游令牌"
              />
              <ActionListCard
                title="复用已有上游令牌"
                badgeColor="bg-sky-100 text-sky-700"
                items={report.upstream_tokens_reused || []}
                emptyText="无复用令牌"
              />
              <ActionListCard
                title="硬删除上游旧/冗余令牌"
                badgeColor="bg-rose-100 text-rose-700"
                items={report.upstream_tokens_to_delete || []}
                emptyText="无待删除的上游旧令牌"
              />
            </div>
          </div>

          {/* 本地渠道变更三栏 */}
          <div>
            <h4 className="mb-2.5 flex items-center gap-1.5 text-sm font-semibold text-slate-800">
              <Server className="h-4 w-4 text-indigo-600" />
              本地多协议渠道 (type=60) 对齐与旧渠道硬删除明细
            </h4>
            <div className="grid grid-cols-1 gap-3 md:grid-cols-3">
              <ActionListCard
                title="新建本地渠道"
                badgeColor="bg-emerald-100 text-emerald-700"
                items={report.channels_to_create || []}
                emptyText="无新建渠道"
              />
              <ActionListCard
                title="就地更新并启用渠道"
                badgeColor="bg-indigo-100 text-indigo-700"
                items={report.channels_to_update || []}
                emptyText="无就地更新渠道"
              />
              <ActionListCard
                title="硬删除本地旧渠道"
                badgeColor="bg-rose-100 text-rose-700"
                items={report.channels_to_delete || []}
                emptyText="无待删除的本地旧渠道"
              />
            </div>
          </div>

          {/* 本地跨用户旧令牌硬删除统计 */}
          {report.local_token_cleanup && (
            <div className="rounded-lg border border-slate-200 bg-slate-50 p-4 text-xs">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-1.5 font-semibold text-slate-800">
                  <Trash2 className="h-4 w-4 text-rose-600" />
                  本地失效分组历史用户令牌硬删除统计：
                  <span className="text-rose-600">
                    待删除 {report.local_token_cleanup.invalid_token_count} 个
                  </span>
                  <span className="text-slate-500">（当前总令牌 {report.local_token_cleanup.total_token_count} 个）</span>
                </div>
                <div className="text-slate-600">
                  异常分组归位至 default 用户数：
                  <span className="ml-1 font-semibold text-indigo-600">{report.local_token_cleanup.orphan_user_count} 人</span>
                </div>
              </div>
              {Object.keys(report.local_token_cleanup.by_group || {}).length > 0 && (
                <div className="mt-2.5 flex flex-wrap gap-1.5">
                  {Object.entries(report.local_token_cleanup.by_group).map(([g, cnt]) => (
                    <span key={g} className="rounded border border-rose-200 bg-white px-2 py-0.5 text-[11px] text-slate-700">
                      {g}: <strong className="text-rose-600">{cnt}</strong>
                    </span>
                  ))}
                </div>
              )}
            </div>
          )}

          {/* 分组倍率对比表 */}
          <div>
            <h4 className="mb-2.5 flex items-center gap-1.5 text-sm font-semibold text-slate-800">
              <Layers className="h-4 w-4 text-indigo-600" />
              同步生效分组与加价后倍率明细 ({report.group_diffs?.length || 0})
            </h4>
            <div className="overflow-x-auto rounded-lg border border-slate-200">
              <table className="w-full text-left text-xs">
                <thead className="bg-slate-50 text-slate-600">
                  <tr>
                    <th className="px-3 py-2">分组名称</th>
                    <th className="px-3 py-2">展示说明</th>
                    <th className="px-3 py-2">模型数</th>
                    <th className="px-3 py-2">上游倍率</th>
                    <th className="px-3 py-2">原本地倍率</th>
                    <th className="px-3 py-2">新本地生效倍率</th>
                    <th className="px-3 py-2">变更状态</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-100">
                  {(report.group_diffs || []).map((g) => (
                    <tr key={g.group_name} className="hover:bg-slate-50/70">
                      <td className="px-3 py-2 font-mono font-semibold text-slate-800">{g.group_name}</td>
                      <td className="px-3 py-2 text-slate-600">{g.description}</td>
                      <td className="px-3 py-2 text-slate-600">{g.model_count}</td>
                      <td className="px-3 py-2 font-mono text-slate-600">{g.upstream_ratio}</td>
                      <td className="px-3 py-2 font-mono text-slate-400">
                        {g.action === 'add' ? '-' : g.old_local_ratio}
                      </td>
                      <td className="px-3 py-2 font-mono font-bold text-indigo-600">{g.new_local_ratio}</td>
                      <td className="px-3 py-2">
                        {g.action === 'add' && (
                          <span className="rounded bg-emerald-100 px-2 py-0.5 text-[11px] font-medium text-emerald-700">新增</span>
                        )}
                        {g.action === 'update' && (
                          <span className="rounded bg-amber-100 px-2 py-0.5 text-[11px] font-medium text-amber-700">更新倍率</span>
                        )}
                        {g.action === 'unchanged' && (
                          <span className="inline-flex items-center gap-1 text-[11px] text-slate-400">
                            <CheckCircle2 className="h-3 w-3" /> 无变化
                          </span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        </div>

        {/* 底部操作栏 */}
        <div className="flex items-center justify-end gap-3 border-t border-slate-200 bg-slate-50 px-6 py-3.5">
          <button
            onClick={onClose}
            className="rounded-lg border border-slate-300 bg-white px-4 py-2 text-xs font-medium text-slate-700 hover:bg-slate-50"
          >
            关闭窗口
          </button>
          {isPreview && onConfirmExecute && (
            <button
              onClick={onConfirmExecute}
              className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-2 text-xs font-semibold text-white shadow-xs hover:bg-indigo-700"
            >
              <Play className="h-3.5 w-3.5" />
              确认无误，立即正式同步
            </button>
          )}
        </div>
      </div>
    </div>
  );
};

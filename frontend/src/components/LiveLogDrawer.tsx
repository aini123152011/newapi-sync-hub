/**
 * @file components/LiveLogDrawer.tsx
 * @description 底部可折叠的 SSE 实时同步终端日志抽屉组件。
 * 采用独立事件类型（history 历史快照覆盖 vs log 实时增量追加）与 useRef 回调稳定化机制，
 * 确保父组件重渲染或网络闪断重连时绝不产生重复刷屏或循环重连。
 */

import React, { useEffect, useRef, useState } from 'react';
import { Terminal, Trash2, Wifi, WifiOff, X } from 'lucide-react';
import { getAuthToken } from '../api/client';
import type { LogEvent } from '../types';

interface LiveLogDrawerProps {
  /** 抽屉是否展开 */
  open: boolean;
  /** 关闭抽屉回调 */
  onClose: () => void;
  /** 收到【实时产生】的同步结束事件时的刷新回调 */
  onSyncFinished?: () => void;
}

/** 底部 SSE 实时日志终端抽屉 */
export const LiveLogDrawer: React.FC<LiveLogDrawerProps> = ({ open, onClose, onSyncFinished }) => {
  const [logs, setLogs] = useState<LogEvent[]>([]);
  const [connected, setConnected] = useState(false);
  const bottomRef = useRef<HTMLDivElement | null>(null);

  // 使用 useRef 保存最新回调引用，避免父组件重渲染导致 EventSource 反复断开重连
  const onSyncFinishedRef = useRef(onSyncFinished);
  useEffect(() => {
    onSyncFinishedRef.current = onSyncFinished;
  }, [onSyncFinished]);

  // 仅在组件挂载时建立唯一一条持久 SSE 连接
  useEffect(() => {
    const token = getAuthToken();
    if (!token) return;

    const es = new EventSource(`/api/v1/sync/stream?token=${encodeURIComponent(token)}`);
    es.onopen = () => setConnected(true);
    es.onerror = () => setConnected(false);

    // 1. 接收服务端连接建立时推送的环形缓冲区历史快照：直接覆盖替换列表，不触发完成刷新回调
    es.addEventListener('history', (e: MessageEvent) => {
      try {
        const hist: LogEvent[] = JSON.parse(e.data);
        if (Array.isArray(hist)) {
          setLogs(hist.slice(-300));
        }
      } catch {
        // 忽略解析异常
      }
    });

    // 2. 接收服务端实时新产生的增量日志：按唯一序号去重追加，仅在实时任务结束时通知外部刷新一次
    es.addEventListener('log', (e: MessageEvent) => {
      try {
        const evt: LogEvent = JSON.parse(e.data);
        setLogs((prev) => {
          if (evt.id && prev.some((x) => x.id === evt.id)) {
            return prev;
          }
          const next = [...prev, evt];
          return next.length > 300 ? next.slice(next.length - 300) : next;
        });
        if (evt.phase === 'DONE' || evt.phase === 'ABORT' || evt.phase === 'ROLLBACK') {
          onSyncFinishedRef.current?.();
        }
      } catch {
        // 忽略心跳帧
      }
    });

    return () => {
      es.close();
      setConnected(false);
    };
  }, []);

  // 新日志到达且抽屉处于打开状态时自动平滑滚动至底部
  useEffect(() => {
    if (open) {
      bottomRef.current?.scrollIntoView({ behavior: 'smooth' });
    }
  }, [logs, open]);

  if (!open) return null;

  /** 根据日志级别映射徽标配色 */
  const levelStyle = (level: string) => {
    switch (level) {
      case 'SUCCESS':
        return 'bg-emerald-500/20 text-emerald-300 border-emerald-500/40';
      case 'WARN':
        return 'bg-amber-500/20 text-amber-300 border-amber-500/40';
      case 'ERROR':
        return 'bg-rose-500/20 text-rose-300 border-rose-500/40';
      default:
        return 'bg-sky-500/20 text-sky-300 border-sky-500/40';
    }
  };

  return (
    <div className="fixed inset-x-0 bottom-0 z-40 border-t border-slate-700 bg-slate-950 text-slate-100 shadow-2xl">
      {/* 抽屉顶部工具栏 */}
      <div className="flex items-center justify-between border-b border-slate-800 px-4 py-2.5">
        <div className="flex items-center gap-3">
          <Terminal className="h-4 w-4 text-indigo-400" />
          <span className="text-sm font-semibold tracking-wide">实时同步日志流 (SSE)</span>
          <span
            className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs ${
              connected ? 'bg-emerald-900/50 text-emerald-300' : 'bg-slate-800 text-slate-400'
            }`}
          >
            {connected ? <Wifi className="h-3 w-3" /> : <WifiOff className="h-3 w-3" />}
            {connected ? '实时监听中' : '重连中'}
          </span>
        </div>
        <div className="flex items-center gap-2">
          <button
            onClick={() => setLogs([])}
            className="inline-flex items-center gap-1 rounded-md px-2.5 py-1 text-xs text-slate-400 hover:bg-slate-800 hover:text-slate-200"
            title="清空屏幕日志"
          >
            <Trash2 className="h-3.5 w-3.5" />
            清屏
          </button>
          <button
            onClick={onClose}
            className="rounded-md p-1 text-slate-400 hover:bg-slate-800 hover:text-white"
            title="收起日志面板"
          >
            <X className="h-4 w-4" />
          </button>
        </div>
      </div>

      {/* 终端滚动内容区 */}
      <div className="h-64 overflow-y-auto px-4 py-3 font-mono text-xs leading-relaxed">
        {logs.length === 0 ? (
          <div className="py-12 text-center text-slate-500">
            暂无同步日志，点击「预演变更」或「立即正式同步」即可实时观测执行过程...
          </div>
        ) : (
          logs.map((item, idx) => (
            <div key={item.id || idx} className="flex items-start gap-2.5 py-0.5 hover:bg-slate-900/60">
              <span className="shrink-0 text-slate-500">{item.timestamp}</span>
              <span className={`shrink-0 rounded border px-1.5 py-0 text-[10px] font-semibold ${levelStyle(item.level)}`}>
                {item.level}
              </span>
              <span className="shrink-0 text-indigo-400">[{item.phase}]</span>
              <span className="break-all text-slate-200">{item.message}</span>
            </div>
          ))
        )}
        <div ref={bottomRef} />
      </div>
    </div>
  );
};

/**
 * @file App.tsx
 * @description 前端主布局容器：管理登录会话状态、侧边导航切换、全局 Toast 通知以及底部 SSE 实时日志终端抽屉。
 */

import React, { useCallback, useEffect, useState } from 'react';
import {
  Boxes,
  History,
  LayoutDashboard,
  LogOut,
  Settings,
  Sliders,
  Terminal,
} from 'lucide-react';
import { apiClient, clearAuthToken, getAuthToken } from './api/client';
import { LiveLogDrawer } from './components/LiveLogDrawer';
import { AuditSnapshotsPage } from './pages/AuditSnapshotsPage';
import { DashboardPage } from './pages/DashboardPage';
import { GroupStudioPage } from './pages/GroupStudioPage';
import { LoginPage } from './pages/LoginPage';
import { ModelExplorerPage } from './pages/ModelExplorerPage';
import { SettingsPage } from './pages/SettingsPage';
import type { DashboardData } from './types';

/** 应用根组件 */
export const App: React.FC = () => {
  const [authed, setAuthed] = useState<boolean>(() => Boolean(getAuthToken()));
  const [activeTab, setActiveTab] = useState<string>('dashboard');
  const [dashboard, setDashboard] = useState<DashboardData | null>(null);
  const [dashLoading, setDashLoading] = useState<boolean>(false);
  const [logOpen, setLogOpen] = useState<boolean>(false);
  const [toast, setToast] = useState<{ msg: string; type: 'success' | 'error' } | null>(null);

  /** 弹出 4 秒自动消失的顶部提示消息 */
  const showToast = useCallback((msg: string, type: 'success' | 'error' = 'success') => {
    setToast({ msg, type });
    setTimeout(() => {
      setToast((prev) => (prev?.msg === msg ? null : prev));
    }, 4200);
  }, []);

  /** 拉取仪表盘核心状态 */
  const loadDashboard = useCallback(async () => {
    if (!getAuthToken()) return;
    setDashLoading(true);
    try {
      const d = await apiClient.getDashboard();
      setDashboard(d);
    } catch {
      // 401 已由 apiClient 自动广播登出事件
    } finally {
      setDashLoading(false);
    }
  }, []);

  useEffect(() => {
    const onUnauth = () => setAuthed(false);
    window.addEventListener('sync-hub-unauthorized', onUnauth);
    return () => window.removeEventListener('sync-hub-unauthorized', onUnauth);
  }, []);

  useEffect(() => {
    if (authed) {
      loadDashboard();
    }
  }, [authed, loadDashboard]);

  if (!authed) {
    return (
      <LoginPage
        onLoginSuccess={() => {
          setAuthed(true);
        }}
      />
    );
  }

  const navItems = [
    { key: 'dashboard', label: '总览监控台', icon: LayoutDashboard },
    { key: 'groups', label: '分组与加价工作台', icon: Sliders },
    { key: 'models', label: '模型四维定价表', icon: Boxes },
    { key: 'settings', label: '调度与系统设置', icon: Settings },
    { key: 'audit', label: '审计与快照回滚', icon: History },
  ];

  return (
    <div className="min-h-screen bg-slate-50 pb-16">
      {/* 顶部导航栏 */}
      <header className="sticky top-0 z-30 border-b border-slate-200 bg-white/95 backdrop-blur">
        <div className="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-3 px-4 py-3 sm:px-6">
          <div className="flex items-center gap-6">
            <div className="flex items-center gap-2.5">
              <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-indigo-600 text-sm font-black text-white">
                S
              </div>
              <div>
                <div className="text-sm font-bold text-slate-900">NewAPI-Sync-Hub</div>
                <div className="text-[11px] text-slate-400">上游同步与精细加价中心</div>
              </div>
            </div>

            <nav className="flex flex-wrap items-center gap-1">
              {navItems.map((it) => {
                const Icon = it.icon;
                const active = activeTab === it.key;
                return (
                  <button
                    key={it.key}
                    onClick={() => setActiveTab(it.key)}
                    className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-semibold transition ${
                      active
                        ? 'bg-indigo-50 text-indigo-700'
                        : 'text-slate-600 hover:bg-slate-100 hover:text-slate-900'
                    }`}
                  >
                    <Icon className="h-3.5 w-3.5" />
                    {it.label}
                  </button>
                );
              })}
            </nav>
          </div>

          <div className="flex items-center gap-2">
            <button
              onClick={() => setLogOpen((v) => !v)}
              className={`inline-flex items-center gap-1.5 rounded-lg border px-3 py-1.5 text-xs font-medium ${
                logOpen
                  ? 'border-slate-900 bg-slate-900 text-white'
                  : 'border-slate-200 bg-white text-slate-700 hover:bg-slate-50'
              }`}
            >
              <Terminal className="h-3.5 w-3.5" />
              实时日志
            </button>
            <button
              onClick={() => {
                clearAuthToken();
                setAuthed(false);
              }}
              className="inline-flex items-center gap-1 rounded-lg border border-slate-200 px-2.5 py-1.5 text-xs text-slate-500 hover:bg-slate-100 hover:text-slate-800"
              title="退出登录"
            >
              <LogOut className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      </header>

      {/* 顶部悬浮 Toast 消息 */}
      {toast && (
        <div className="fixed top-16 right-6 z-50 max-w-md animate-bounce rounded-xl border px-4 py-3 text-xs font-semibold shadow-lg bg-white border-slate-200">
          <span className={toast.type === 'error' ? 'text-rose-600' : 'text-emerald-700'}>{toast.msg}</span>
        </div>
      )}

      {/* 主内容视图区 */}
      <main className="mx-auto max-w-7xl px-4 py-6 sm:px-6">
        {activeTab === 'dashboard' && (
          <DashboardPage
            data={dashboard}
            loading={dashLoading}
            onRefresh={loadDashboard}
            onOpenLogs={() => setLogOpen(true)}
            onNavigate={setActiveTab}
            onToast={showToast}
          />
        )}
        {activeTab === 'groups' && (
          <GroupStudioPage onToast={showToast} onOpenLogs={() => setLogOpen(true)} />
        )}
        {activeTab === 'models' && (
          <ModelExplorerPage onToast={showToast} onOpenLogs={() => setLogOpen(true)} />
        )}
        {activeTab === 'settings' && (
          <SettingsPage onToast={showToast} onOpenLogs={() => setLogOpen(true)} />
        )}
        {activeTab === 'audit' && (
          <AuditSnapshotsPage onToast={showToast} onOpenLogs={() => setLogOpen(true)} />
        )}
      </main>

      {/* 底部 SSE 实时日志抽屉 */}
      <LiveLogDrawer
        open={logOpen}
        onClose={() => setLogOpen(false)}
        onSyncFinished={() => {
          loadDashboard();
        }}
      />
    </div>
  );
};

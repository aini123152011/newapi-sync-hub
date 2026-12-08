// Package scheduler 封装基于 robfig/cron/v3 的动态热更新定时同步调度管理器。
// 支持标准 5 段 Cron 表达式（如默认每 1 小时 "0 * * * *"）及 "@every 1h" 简写语法，
// 前端修改周期后可在内存中毫秒级即时生效，无需重启服务进程。
package scheduler

import (
	"context"
	"fmt"
	"sync"
	"time"

	"newapi-sync-hub/internal/engine"
	"newapi-sync-hub/internal/sse"

	"github.com/robfig/cron/v3"
)

// Status 调度器当前运行状态快照。
type Status struct {
	Enabled     bool       `json:"enabled"`       // 定时任务是否开启
	CronExpr    string     `json:"cron_expr"`     // 当前生效的 Cron 表达式
	NextRunAt   *time.Time `json:"next_run_at"`   // 下次计划触发时间（未启用时为 nil）
	FutureRuns  []string   `json:"future_runs"`   // 未来 3 次预计触发时间预览
}

// Manager 动态定时调度器实例。
type Manager struct {
	mu         sync.Mutex
	c          *cron.Cron
	entryID    cron.EntryID
	enabled    bool
	expr       string
	reconciler *engine.Reconciler
	broker     *sse.Broker
}

// NewManager 创建定时调度管理器并启动后台时钟协程。
func NewManager(rec *engine.Reconciler, broker *sse.Broker) *Manager {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	c := cron.New(cron.WithParser(parser))
	c.Start()
	return &Manager{
		c:          c,
		reconciler: rec,
		broker:     broker,
	}
}

// Apply 验证并热更新定时任务表达式与启用开关。
func (m *Manager) Apply(enabled bool, expr string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if expr == "" {
		expr = "0 * * * *"
	}
	// 先校验表达式合法性
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	if _, err := parser.Parse(expr); err != nil {
		return fmt.Errorf("无效的 Cron 定时表达式 [%s]: %w", expr, err)
	}

	if m.entryID != 0 {
		m.c.Remove(m.entryID)
		m.entryID = 0
	}
	m.enabled = enabled
	m.expr = expr

	if enabled {
		id, err := m.c.AddFunc(expr, func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			_, _, _ = m.reconciler.RunSync(ctx, engine.SyncOptions{
				TriggerSource: "cron",
				DryRun:        false,
			})
		})
		if err != nil {
			return err
		}
		m.entryID = id
	}
	return nil
}

// GetStatus 获取调度器当前启用状态、下次触发时间及未来 3 次触发时间列表。
func (m *Manager) GetStatus() Status {
	m.mu.Lock()
	defer m.mu.Unlock()

	st := Status{
		Enabled:    m.enabled,
		CronExpr:   m.expr,
		FutureRuns: []string{},
	}
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	if sched, err := parser.Parse(m.expr); err == nil {
		t := time.Now()
		for i := 0; i < 3; i++ {
			t = sched.Next(t)
			if !t.IsZero() {
				st.FutureRuns = append(st.FutureRuns, t.Format("2006-01-02 15:04:05"))
			}
		}
	}
	if m.enabled && m.entryID != 0 {
		entry := m.c.Entry(m.entryID)
		if !entry.Next.IsZero() {
			next := entry.Next
			st.NextRunAt = &next
		}
	}
	return st
}

// Stop 优雅停止后台定时调度器。
func (m *Manager) Stop() {
	m.c.Stop()
}

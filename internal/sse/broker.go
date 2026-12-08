// Package sse 实现并发安全的服务端实时事件流（Server-Sent Events）广播中心。
// 为每条日志分配自增唯一序号，并在推送时区分「初始历史快照（history）」与「实时增量事件（log）」，
// 彻底避免前端重连时重复追加日志或被历史完成事件误触发刷新。
package sse

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// LogEvent 单条实时同步日志事件结构。
type LogEvent struct {
	ID        uint64 `json:"id"`        // 全局自增唯一日志序号
	Timestamp string `json:"timestamp"` // 格式化时间戳（HH:mm:ss）
	Level     string `json:"level"`     // 日志级别：INFO | WARN | ERROR | SUCCESS
	Phase     string `json:"phase"`     // 所属同步阶段标识
	Message   string `json:"message"`   // 中文日志正文
}

// Broker SSE 订阅客户端管理与日志环形缓冲广播器。
type Broker struct {
	seq     atomic.Uint64
	mu      sync.RWMutex
	clients map[chan LogEvent]struct{}
	history []LogEvent
	maxHist int
}

// NewBroker 创建指定历史缓存容量的 SSE 广播器。
func NewBroker(maxHistory int) *Broker {
	if maxHistory <= 0 {
		maxHistory = 200
	}
	return &Broker{
		clients: make(map[chan LogEvent]struct{}),
		history: make([]LogEvent, 0, maxHistory),
		maxHist: maxHistory,
	}
}

// Publish 记录一条新日志并异步非阻塞推送给所有在线 SSE 客户端。
func (b *Broker) Publish(level, phase, format string, args ...any) {
	evt := LogEvent{
		ID:        b.seq.Add(1),
		Timestamp: time.Now().Format("15:04:05"),
		Level:     level,
		Phase:     phase,
		Message:   fmt.Sprintf(format, args...),
	}
	b.mu.Lock()
	if len(b.history) >= b.maxHist {
		b.history = append(b.history[1:], evt)
	} else {
		b.history = append(b.history, evt)
	}
	for ch := range b.clients {
		select {
		case ch <- evt:
		default:
			// 若慢速客户端通道已满则跳过，避免阻塞核心同步引擎
		}
	}
	b.mu.Unlock()
}

// Subscribe 注册一个新的客户端监听通道，并同时返回当前历史日志快照与取消订阅闭包。
func (b *Broker) Subscribe() (<-chan LogEvent, []LogEvent, func()) {
	ch := make(chan LogEvent, 64)
	b.mu.Lock()
	b.clients[ch] = struct{}{}
	histCopy := make([]LogEvent, len(b.history))
	copy(histCopy, b.history)
	b.mu.Unlock()

	unsubscribe := func() {
		b.mu.Lock()
		if _, ok := b.clients[ch]; ok {
			delete(b.clients, ch)
			close(ch)
		}
		b.mu.Unlock()
	}
	return ch, histCopy, unsubscribe
}

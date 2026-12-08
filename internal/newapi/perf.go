// Package newapi 扩展上游模型健康状态、首字延迟 (TTFT)、总延迟与生成吞吐 (TPS) 实时监控指标拉取接口。
package newapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// PerfAggregate 模型性能汇总均值结构。
type PerfAggregate struct {
	AvgLatencyMs int64   `json:"avg_latency_ms"` // 平均端到端总延迟（毫秒）
	SuccessRate  float64 `json:"success_rate"`   // 请求成功率百分比（0~100）
	AvgTps       float64 `json:"avg_tps"`        // 平均输出吞吐速率（Tokens / 秒）
}

// PerfSuccessPoint 单个小时桶的可用率采样点（用于前端绘制 24h 健康状态绿条）。
type PerfSuccessPoint struct {
	Ts          int64   `json:"ts"`           // 小时桶起始 Unix 时间戳（秒）
	SuccessRate float64 `json:"success_rate"` // 该小时成功率百分比（0~100）
}

// PerfModelSummary /api/perf-metrics/summary 返回的单模型 24h 汇总及状态序列。
type PerfModelSummary struct {
	ModelName           string             `json:"model_name"`                      // 模型名称
	AvgLatencyMs        int64              `json:"avg_latency_ms"`                  // 平均总延迟（毫秒）
	SuccessRate         float64            `json:"success_rate"`                    // 综合成功率（%）
	AvgTps              float64            `json:"avg_tps"`                         // 平均吞吐（Tokens/s）
	RecentSuccessSeries []PerfSuccessPoint `json:"recent_success_series,omitempty"` // 最近 24 小时逐小时健康状态点
}

// PerfSummaryAllData 全局模型健康与性能汇总响应主体。
type PerfSummaryAllData struct {
	Summary     *PerfAggregate     `json:"summary"`      // 全站综合延迟、成功率与 TPS
	WindowStart int64              `json:"window_start"` // 统计窗口起始时间戳
	WindowEnd   int64              `json:"window_end"`   // 统计窗口截止时间戳
	Models      []PerfModelSummary `json:"models"`       // 各模型性能汇总列表
}

// PerfBucketPoint 单小时分时性能明细采样点。
type PerfBucketPoint struct {
	Ts           int64   `json:"ts"`             // 小时桶起始 Unix 时间戳（秒）
	AvgTtftMs    int64   `json:"avg_ttft_ms"`    // 平均首字响应时间 TTFT（毫秒）
	AvgLatencyMs int64   `json:"avg_latency_ms"` // 平均总延迟（毫秒）
	SuccessRate  float64 `json:"success_rate"`   // 成功率百分比（0~100）
	AvgTps       float64 `json:"avg_tps"`        // 平均吞吐速率（Tokens/s）
}

// PerfGroupSeries 单个分组维度的模型分时性能曲线数据。
type PerfGroupSeries struct {
	Group        string            `json:"group"`          // 分组名
	AvgTtftMs    int64             `json:"avg_ttft_ms"`    // 该组平均首字延迟（毫秒）
	AvgLatencyMs int64             `json:"avg_latency_ms"` // 该组平均总延迟（毫秒）
	SuccessRate  float64           `json:"success_rate"`   // 该组成功率（%）
	AvgTps       float64           `json:"avg_tps"`        // 该组平均吞吐（Tokens/s）
	Series       []PerfBucketPoint `json:"series"`         // 逐小时采样点序列
}

// PerfModelDetailData /api/perf-metrics?model=xxx 返回的单模型全分组分时明细。
type PerfModelDetailData struct {
	ModelName   string            `json:"model_name"`   // 模型名
	Summary     *PerfAggregate    `json:"summary"`      // 该模型综合汇总
	Series      []PerfBucketPoint `json:"series"`       // 跨分组聚合逐小时序列
	WindowStart int64             `json:"window_start"` // 窗口起点
	WindowEnd   int64             `json:"window_end"`   // 窗口终点
	Groups      []PerfGroupSeries `json:"groups"`       // 按分组拆分的逐小时明细列表
}

// GetPerfMetricsSummary 调用上游 GET /api/perf-metrics/summary 拉取全站模型状态、延迟与吞吐概览。
func (c *Client) GetPerfMetricsSummary(ctx context.Context, hours int) (*PerfSummaryAllData, error) {
	if hours <= 0 {
		hours = 24
	}
	path := fmt.Sprintf("/api/perf-metrics/summary?hours=%d", hours)
	raw, err := c.doRaw(ctx, http.MethodGet, path, nil, true)
	if err != nil {
		return nil, err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("解析 perf-metrics/summary 外层响应失败: %w", err)
	}
	if !env.Success {
		return nil, fmt.Errorf("上游 perf-metrics/summary 返回失败: %s", env.Message)
	}
	var data PerfSummaryAllData
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return nil, fmt.Errorf("解析 perf-metrics/summary 数据失败: %w", err)
	}
	return &data, nil
}

// GetModelPerfMetrics 调用上游 GET /api/perf-metrics?model=...&hours=... 拉取单模型按分组拆分的逐小时 TTFT/延迟/吞吐明细。
func (c *Client) GetModelPerfMetrics(ctx context.Context, modelName string, hours int) (*PerfModelDetailData, error) {
	if hours <= 0 {
		hours = 24
	}
	q := url.Values{}
	q.Set("model", modelName)
	q.Set("hours", strconv.Itoa(hours))
	raw, err := c.doRaw(ctx, http.MethodGet, "/api/perf-metrics?"+q.Encode(), nil, true)
	if err != nil {
		return nil, err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	if !env.Success {
		return nil, fmt.Errorf("拉取模型 [%s] 性能明细失败: %s", modelName, env.Message)
	}
	var data PerfModelDetailData
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return nil, err
	}
	return &data, nil
}

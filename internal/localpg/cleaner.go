// Package localpg 提供面向目标站 New API PostgreSQL 数据库的维护与性能回写连接器。
// 支持同机内网直连与异地独立服务器「内置加密 SSH 隧道 + Docker 容器名自动桥接解析」两种连接模式，
// 使得异地部署时目标服务器无需向公网暴露 5432 数据库端口。
package localpg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/ssh"
)

// SyntheticRequestWeight 合成回写 perf_metrics 小时桶使用的固定基准请求权重（10000 可无损还原 2 位小数成功率与 TPS）。
const SyntheticRequestWeight int64 = 10000

// containerNamePattern 校验合法 Docker 容器名（仅允许字母、数字、下划线、短横线与点，严防命令注入）。
var containerNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

// SSHTunnelConfig 跨服务器连接目标 PostgreSQL 时的内置 SSH 隧道配置。
type SSHTunnelConfig struct {
	Enabled    bool   // 是否开启 SSH 隧道转发
	Host       string // 目标宿主机 SSH 地址
	Port       int    // SSH 端口（默认 22）
	User       string // SSH 登录用户名
	AuthType   string // 认证类型：password | key
	Password   string // SSH 密码明文
	PrivateKey string // SSH PEM 私钥明文
	Passphrase string // 私钥保护口令（可选）
}

// LegacyTokenSummary 目标库待清理的用户令牌与用户分组统计摘要。
type LegacyTokenSummary struct {
	InvalidTokenCount int            `json:"invalid_token_count"` // 即将被硬删除的失效分组令牌总数
	TotalTokenCount   int            `json:"total_token_count"`   // 当前全部用户令牌总数
	ByGroup           map[string]int `json:"by_group"`            // 待删除令牌按原分组统计分布
	OrphanUserCount   int            `json:"orphan_user_count"`   // 分组已失效、需归位至 default 的用户数量
}

// PerfBucketRow 待写入目标站 public.perf_metrics 表的单行折算记录。
type PerfBucketRow struct {
	ModelName      string
	Group          string
	BucketTs       int64
	RequestCount   int64
	SuccessCount   int64
	TotalLatencyMs int64
	TtftSumMs      int64
	TtftCount      int64
	OutputTokens   int64
	GenerationMs   int64
}

// BuildPerfBucketRow 将上游单小时采样均值（成功率、TTFT、总延迟、TPS）按 New API 原生聚合公式精确逆向折算为 perf_metrics 行数据。
func BuildPerfBucketRow(modelName, group string, bucketTs, avgTtftMs, avgLatencyMs int64, successRate, avgTps float64, rttOffsetMs int) PerfBucketRow {
	sr := math.Max(0, math.Min(100, successRate))
	succCnt := int64(math.Round(float64(SyntheticRequestWeight) * (sr / 100.0)))

	lat := avgLatencyMs
	if lat > 0 && rttOffsetMs > 0 {
		lat += int64(rttOffsetMs)
	}
	if lat < 0 {
		lat = 0
	}
	// 注意：New API pkg/perf_metrics/metrics.go 中 avg_latency_ms = total_latency_ms / request_count
	totalLat := lat * SyntheticRequestWeight

	var ttftSum, ttftCnt int64
	if avgTtftMs > 0 {
		t := avgTtftMs
		if rttOffsetMs > 0 {
			t += int64(rttOffsetMs)
		}
		ttftCnt = SyntheticRequestWeight
		ttftSum = t * SyntheticRequestWeight
	}

	// 注意：New API 中 avg_tps = output_tokens / (generation_ms / 1000.0)
	var outTokens, genMs int64
	if avgTps > 0 {
		genMs = SyntheticRequestWeight * 1000 // 10,000 秒基准生成时长
		outTokens = int64(math.Round(avgTps * float64(SyntheticRequestWeight)))
	}

	return PerfBucketRow{
		ModelName:      modelName,
		Group:          group,
		BucketTs:       bucketTs,
		RequestCount:   SyntheticRequestWeight,
		SuccessCount:   succCnt,
		TotalLatencyMs: totalLat,
		TtftSumMs:      ttftSum,
		TtftCount:      ttftCnt,
		OutputTokens:   outTokens,
		GenerationMs:   genMs,
	}
}

// openPG 建立到目标 PostgreSQL 的连接；若启用了 SSH 隧道，则自动建立加密隧道并支持解析远端 Docker 容器内网 IP。
func openPG(ctx context.Context, dsn string, tunnel SSHTunnelConfig) (*pgx.Conn, func(), error) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return nil, nil, errors.New("未配置目标站 PostgreSQL 连接串")
	}
	pgCfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, nil, fmt.Errorf("解析 PostgreSQL 连接串失败: %w", err)
	}

	if !tunnel.Enabled {
		conn, err := pgx.ConnectConfig(ctx, pgCfg)
		if err != nil {
			return nil, nil, err
		}
		return conn, func() { _ = conn.Close(context.Background()) }, nil
	}

	// 构建 SSH 客户端鉴权配置
	sshHost := strings.TrimSpace(tunnel.Host)
	if sshHost == "" {
		return nil, nil, errors.New("已启用 SSH 隧道但未填写目标服务器 SSH 地址")
	}
	sshPort := tunnel.Port
	if sshPort <= 0 {
		sshPort = 22
	}
	sshUser := strings.TrimSpace(tunnel.User)
	if sshUser == "" {
		sshUser = "root"
	}

	var authMethods []ssh.AuthMethod
	if tunnel.AuthType == "key" {
		keyBytes := []byte(strings.TrimSpace(tunnel.PrivateKey))
		if len(keyBytes) == 0 {
			return nil, nil, errors.New("SSH 认证方式设为私钥，但未配置私钥 PEM 内容")
		}
		var signer ssh.Signer
		var kerr error
		if tunnel.Passphrase != "" {
			signer, kerr = ssh.ParsePrivateKeyWithPassphrase(keyBytes, []byte(tunnel.Passphrase))
		} else {
			signer, kerr = ssh.ParsePrivateKey(keyBytes)
		}
		if kerr != nil {
			return nil, nil, fmt.Errorf("解析 SSH 私钥失败: %w", kerr)
		}
		authMethods = append(authMethods, ssh.PublicKeys(signer))
	} else {
		if tunnel.Password == "" {
			return nil, nil, errors.New("SSH 认证方式设为密码，但未配置 SSH 登录密码")
		}
		authMethods = append(authMethods, ssh.Password(tunnel.Password))
	}

	sshClientCfg := &ssh.ClientConfig{
		User:            sshUser,
		Auth:            authMethods,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         12 * time.Second,
	}
	sshAddr := net.JoinHostPort(sshHost, strconv.Itoa(sshPort))
	sshCli, err := ssh.Dial("tcp", sshAddr, sshClientCfg)
	if err != nil {
		return nil, nil, fmt.Errorf("建立 SSH 隧道连接 (%s) 失败: %w", sshAddr, err)
	}

	// 自定义 pgx 底层拨号器：全程经由加密 SSH 通道连接远端数据库（若目标主机名为 Docker 容器名则自动查询桥接 IP）
	pgCfg.ConnectTimeout = 12 * time.Second
	pgCfg.DialFunc = func(dialCtx context.Context, network, addr string) (net.Conn, error) {
		c, dialErr := sshCli.Dial("tcp", addr)
		if dialErr == nil {
			return c, nil
		}
		host, port, splitErr := net.SplitHostPort(addr)
		if splitErr != nil || host == "127.0.0.1" || host == "localhost" || net.ParseIP(host) != nil {
			return nil, dialErr
		}
		// 若 DSN 中填写的是远端 Docker 容器名（如 new-api-postgres），在远端宿主机通过 docker inspect 解析其容器桥接 IP
		resolvedIP, rerr := resolveContainerIPViaSSH(sshCli, host)
		if rerr != nil || resolvedIP == "" {
			return nil, fmt.Errorf("SSH 隧道直连 [%s] 失败 (%v)，尝试解析容器 IP 亦失败: %v", addr, dialErr, rerr)
		}
		return sshCli.Dial("tcp", net.JoinHostPort(resolvedIP, port))
	}

	conn, err := pgx.ConnectConfig(ctx, pgCfg)
	if err != nil {
		_ = sshCli.Close()
		return nil, nil, fmt.Errorf("通过 SSH 隧道连接目标 PostgreSQL 失败: %w", err)
	}
	cleanup := func() {
		_ = conn.Close(context.Background())
		_ = sshCli.Close()
	}
	return conn, cleanup, nil
}

// resolveContainerIPViaSSH 在已认证的 SSH 会话上安全查询指定 Docker 容器的第一个内网桥接 IPv4 地址。
func resolveContainerIPViaSSH(cli *ssh.Client, containerName string) (string, error) {
	if !containerNamePattern.MatchString(containerName) {
		return "", errors.New("非法容器主机名格式")
	}
	sess, err := cli.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()

	var stdout bytes.Buffer
	sess.Stdout = &stdout
	cmd := fmt.Sprintf("docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}' %s", containerName)
	if err := sess.Run(cmd); err != nil {
		return "", err
	}
	fields := strings.Fields(stdout.String())
	if len(fields) == 0 {
		return "", errors.New("容器未分配桥接网络 IP")
	}
	return fields[0], nil
}

// Ping 测试目标站 PostgreSQL 连接（直连或经由 SSH 隧道）是否正常。
func Ping(ctx context.Context, dsn string, tunnel SSHTunnelConfig) error {
	conn, closeFn, err := openPG(ctx, dsn, tunnel)
	if err != nil {
		return err
	}
	defer closeFn()
	var one int
	return conn.QueryRow(ctx, "SELECT 1").Scan(&one)
}

// InspectCleanup 预览统计目标库将被清理的旧令牌与需归位分组的用户数量（只读不写）。
func InspectCleanup(ctx context.Context, dsn string, tunnel SSHTunnelConfig, activeGroups []string, purgeAllTokens bool) (*LegacyTokenSummary, error) {
	if strings.TrimSpace(dsn) == "" {
		return &LegacyTokenSummary{ByGroup: map[string]int{}}, nil
	}
	conn, closeFn, err := openPG(ctx, dsn, tunnel)
	if err != nil {
		return nil, err
	}
	defer closeFn()

	allowedTokenGroups := buildAllowedGroups(activeGroups, true)
	allowedUserGroups := buildAllowedGroups(activeGroups, false)

	summary := &LegacyTokenSummary{ByGroup: make(map[string]int)}
	_ = conn.QueryRow(ctx, `SELECT COUNT(*) FROM tokens WHERE deleted_at IS NULL`).Scan(&summary.TotalTokenCount)

	rows, err := conn.Query(ctx, `SELECT COALESCE("group", ''), COUNT(*) FROM tokens WHERE deleted_at IS NULL GROUP BY COALESCE("group", '')`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var g string
		var cnt int
		if err := rows.Scan(&g, &cnt); err == nil {
			if purgeAllTokens || !allowedTokenGroups[g] {
				label := g
				if label == "" {
					label = "(空分组)"
				}
				summary.ByGroup[label] += cnt
				summary.InvalidTokenCount += cnt
			}
		}
	}
	rows.Close()

	uRows, err := conn.Query(ctx, `SELECT COALESCE("group", ''), COUNT(*) FROM users WHERE deleted_at IS NULL GROUP BY COALESCE("group", '')`)
	if err == nil {
		for uRows.Next() {
			var g string
			var cnt int
			if err := uRows.Scan(&g, &cnt); err == nil {
				if !allowedUserGroups[g] {
					summary.OrphanUserCount += cnt
				}
			}
		}
		uRows.Close()
	}
	return summary, nil
}

// ExecuteCleanup 在单个数据库事务中硬删除失效分组（或全量）用户令牌，并将孤儿分组用户归位至 default。
func ExecuteCleanup(ctx context.Context, dsn string, tunnel SSHTunnelConfig, activeGroups []string, purgeAllTokens bool) (deletedTokens int, normalizedUsers int, err error) {
	if strings.TrimSpace(dsn) == "" {
		return 0, 0, nil
	}
	conn, closeFn, err := openPG(ctx, dsn, tunnel)
	if err != nil {
		return 0, 0, err
	}
	defer closeFn()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if purgeAllTokens {
		tag, err := tx.Exec(ctx, `DELETE FROM tokens`)
		if err != nil {
			return 0, 0, err
		}
		deletedTokens = int(tag.RowsAffected())
	} else {
		validList := make([]string, 0, len(activeGroups)+1)
		for _, g := range activeGroups {
			if g != "" {
				validList = append(validList, g)
			}
		}
		validList = append(validList, "auto")
		tag, err := tx.Exec(ctx, `DELETE FROM tokens WHERE COALESCE("group", '') = '' OR NOT ("group" = ANY($1))`, validList)
		if err != nil {
			return 0, 0, err
		}
		deletedTokens = int(tag.RowsAffected())
	}

	userValid := make([]string, 0, len(activeGroups)+1)
	hasDefault := false
	for _, g := range activeGroups {
		if g != "" {
			userValid = append(userValid, g)
			if g == "default" {
				hasDefault = true
			}
		}
	}
	if !hasDefault {
		userValid = append(userValid, "default")
	}
	uTag, err := tx.Exec(ctx, `UPDATE users SET "group" = 'default' WHERE deleted_at IS NULL AND (COALESCE("group", '') = '' OR NOT ("group" = ANY($1)))`, userValid)
	if err != nil {
		return 0, 0, err
	}
	normalizedUsers = int(uTag.RowsAffected())

	if err := tx.Commit(ctx); err != nil {
		return 0, 0, err
	}
	return deletedTokens, normalizedUsers, nil
}

// UpsertPerfMetrics 批量幂等回写模型分时健康状态、TTFT、延迟与吞吐指标到目标站 public.perf_metrics 表。
// mode 为 "fill_empty" 时仅填充本地无真实流量空桶（或更新此前由 Sync-Hub 写入的合成桶），保护本地真实调用采样不被冲掉；
// mode 为 "overwrite" 时无条件以上游大样本指标覆盖所有对应小时桶。
func UpsertPerfMetrics(ctx context.Context, dsn string, tunnel SSHTunnelConfig, rows []PerfBucketRow, mode string) (int, error) {
	if strings.TrimSpace(dsn) == "" || len(rows) == 0 {
		return 0, nil
	}
	conn, closeFn, err := openPG(ctx, dsn, tunnel)
	if err != nil {
		return 0, err
	}
	defer closeFn()

	var sqlStmt string
	if mode == "overwrite" {
		sqlStmt = `
INSERT INTO perf_metrics (model_name, "group", bucket_ts, request_count, success_count, total_latency_ms, ttft_sum_ms, ttft_count, output_tokens, generation_ms)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (model_name, "group", bucket_ts) DO UPDATE SET
	request_count    = EXCLUDED.request_count,
	success_count    = EXCLUDED.success_count,
	total_latency_ms = EXCLUDED.total_latency_ms,
	ttft_sum_ms      = EXCLUDED.ttft_sum_ms,
	ttft_count       = EXCLUDED.ttft_count,
	output_tokens    = EXCLUDED.output_tokens,
	generation_ms    = EXCLUDED.generation_ms`
	} else {
		// fill_empty 默认模式：仅当目标桶尚无流量或为 Sync-Hub 合成权重行（request_count = SyntheticRequestWeight）时更新
		sqlStmt = fmt.Sprintf(`
INSERT INTO perf_metrics (model_name, "group", bucket_ts, request_count, success_count, total_latency_ms, ttft_sum_ms, ttft_count, output_tokens, generation_ms)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (model_name, "group", bucket_ts) DO UPDATE SET
	request_count    = EXCLUDED.request_count,
	success_count    = EXCLUDED.success_count,
	total_latency_ms = EXCLUDED.total_latency_ms,
	ttft_sum_ms      = EXCLUDED.ttft_sum_ms,
	ttft_count       = EXCLUDED.ttft_count,
	output_tokens    = EXCLUDED.output_tokens,
	generation_ms    = EXCLUDED.generation_ms
WHERE perf_metrics.request_count = 0 OR perf_metrics.request_count = %d`, SyntheticRequestWeight)
	}

	batch := &pgx.Batch{}
	for _, r := range rows {
		batch.Queue(sqlStmt,
			r.ModelName, r.Group, r.BucketTs,
			r.RequestCount, r.SuccessCount, r.TotalLatencyMs,
			r.TtftSumMs, r.TtftCount, r.OutputTokens, r.GenerationMs,
		)
	}

	br := conn.SendBatch(ctx, batch)
	affected := 0
	for range rows {
		tag, execErr := br.Exec()
		if execErr == nil {
			affected += int(tag.RowsAffected())
		}
	}
	_ = br.Close()
	return affected, nil
}

// buildAllowedGroups 构建允许保留的分组白名单哈希集合。
func buildAllowedGroups(activeGroups []string, allowAuto bool) map[string]bool {
	m := make(map[string]bool, len(activeGroups)+2)
	for _, g := range activeGroups {
		if g != "" {
			m[g] = true
		}
	}
	if allowAuto {
		m["auto"] = true
	}
	return m
}

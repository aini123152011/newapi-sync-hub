# NewAPI-Sync-Hub

面向 **[New API](https://github.com/QuantumNous/new-api) (`v1.0.0-rc+`)** 的全栈一体化自动同步控制台，用于将上游 New API 站点的**分组体系、专属令牌、多协议渠道、四维定价、多级加价策略及 24 小时模型健康/延迟/吞吐指标**全自动对齐至目标站。

前后端编译为**单一约 25 MB 轻量 Docker 镜像**（后端 Go `embed.FS` 内嵌 React SPA + 内置 SQLite WAL，常驻内存约 **20 MB**），无外部数据库依赖，支持 **1Panel 同机内网部署** 与 **异地独立服务器 SSH 隧道部署**。

---

## 目录

- [架构与工作流](#架构与工作流)
- [核心功能](#核心功能)
- [技术栈](#技术栈)
- [快速部署](#快速部署)
  - [方式 A：同机 Docker Compose 部署（1Panel 推荐）](#方式-a同机-docker-compose-部署1panel-推荐)
  - [方式 B：异地独立服务器部署（内置 SSH 隧道）](#方式-b异地独立服务器部署内置-ssh-隧道)
- [环境变量说明](#环境变量说明)
- [首次使用指南](#首次使用指南)
- [告警通知配置](#告警通知配置)
- [安全设计与风控护栏](#安全设计与风控护栏)
- [常见问题 (FAQ)](#常见问题-faq)

---

## 架构与工作流

```mermaid
flowchart LR
    UP["上游 New API\n分组 / 定价 / 令牌 / 24h 性能指标"]
    HUB["NewAPI-Sync-Hub\nGo + React 单容器控制台\nSQLite WAL + AES-256-GCM"]
    LOCAL_API["目标 New API\n管理 API (渠道 / 计费 Options)"]
    LOCAL_PG["目标 PostgreSQL\n失效令牌清理 / perf_metrics 回写"]
    ALERT["消息通知\nServer酱 / 飞书 / 钉钉 / 企微 / Webhook"]

    UP -->|"1. 拉取定价、分组与分时健康/TPS"| HUB
    UP <-->|"2. 按活跃分组自动签发/清理上游 Key"| HUB
    HUB -->|"3. 同步前快照 + type=60 渠道与四维定价对齐"| LOCAL_API
    HUB -->|"4. 内网直连或内置加密 SSH 隧道"| LOCAL_PG
    HUB -->|"5. 变更摘要 / 熔断 / 低余额预警"| ALERT
```

---

## 核心功能

### 1. 多级自定义加价与单分组策略工作室
- **四维定价 1:1 锚定上游**：自动同步模型输入倍率、补全倍率、按次价格与缓存倍率。
- **灵活分组加价**：支持设置**全局默认加价乘数**，并可针对任意单个分组独立选择：
  - `跟随全局`（Inherit）
  - `独立乘数`（Multiplier）
  - `锁定固定倍率`（Fixed）
- **精细化分组控制**：支持单分组启用/停用、自定义展示说明、AutoGroups 自动降级优先级、模型黑名单通配符过滤（如 `*-test*, *preview*`），前端实时试算毛利率并提示价格倒挂风险。
- **单分组独立上游地址覆盖（防 524 直连）**：支持为生图、视频或长耗时思考模型分组单独配置直连上游地址（绕过 Cloudflare 100 秒超时），其余分组继续走全局地址。

### 2. 上游 24h 模型健康状态、TTFT、延迟与吞吐 (TPS) 同步
- 控制台实时可视化透视上游各模型近 24 小时逐小时健康绿条、成功率、平均响应延迟与吞吐（Tokens/s）。
- 6 路有界并发拉取上游分时/分组性能指标，并按 New API 原生聚合公式逆向折算回写至目标库 `public.perf_metrics` 表：
  - **仅补齐无本地流量空桶（推荐）**：不覆盖目标站已有的真实用户流量统计；
  - **全量覆盖对齐**：与上游 24h 指标曲线保持完全一致；
  - 支持配置**跨机网络 RTT 延迟补偿（ms）**与拉取时间窗口（24h / 48h / 72h / 7 天）。

### 3. 上下游令牌与渠道全生命周期自动对齐
- 为每个活跃上游分组自动签发无限额专属令牌（调用 `POST /api/token/{id}/key` 提取完整明文并加密缓存）。
- 自动维护目标站 `type=60`（New API 原生多协议聚合）渠道，重建路由模型与分组映射。
- **精准硬删除清理**：可选自动硬删除上游下线/空模型/重复旧令牌、目标站非托管旧渠道（支持勾选**受保护渠道白名单**）以及绑定在已下线分组上的失效用户令牌，并将孤儿分组用户安全归位至 `default`。

### 4. 双模式部署与内置 SSH 数据库加密隧道
- **同机部署**：直接接入目标 `new-api` Docker 内网，零公网暴露通信。
- **异地独立部署**：部署在任意第三方服务器，管理接口走目标站 HTTPS，PostgreSQL 维护与 `perf_metrics` 回写通过**内置加密 SSH 隧道 + 远端 Docker 容器桥接 IP 自动解析**完成，目标服务器 **5432 端口无需对公网开放**。

### 5. 可观测性与安全运维体验
- **动态热更新调度**：默认每 `1 小时`（`0 * * * *`）自动同步，支持标准 5 段 Cron 或 `@every` 语法，修改后内存即时热重载，无需重启容器。
- **零写入 Dry-Run 差异预演**：正式同步前可预览完整的分组倍率变化、渠道与令牌增删改 Diff 报表。
- **SSE 实时日志流**：前端底部抽屉实时展示七阶段同步进度与详细日志。
- **同步前快照一键回滚**：每次正式覆盖前自动备份目标站核心计费 Options 与渠道元数据，支持一键回滚。

---

## 技术栈

| 层级 | 选型 |
| :--- | :--- |
| **后端** | Go 1.25 · Gin · GORM · `glebarez/sqlite`（纯 Go SQLite WAL）· `pgx/v5` · `robfig/cron/v3` · `golang.org/x/crypto/ssh` |
| **前端** | React 19 · TypeScript · Vite 6 · Tailwind CSS 4 · Lucide Icons |
| **打包交付** | 多阶段 Dockerfile（`node:22-alpine` → `golang:alpine` → `alpine:3.20`），通过 `embed.FS` 打包为单二进制镜像 |

---

## 快速部署

### 方式 A：同机 Docker Compose 部署（1Panel 推荐）

适用于与目标 New API 部署在同一台服务器（同机可直接加入 New API 的 Docker 网络）。

```bash
# 1. 拉取代码
git clone https://github.com/aini123152011/newapi-sync-hub.git
cd newapi-sync-hub

# 2. 生成环境变量文件
cp .env.example .env

# 3. 生成 32 字节随机主密钥（填入 .env 的 MASTER_KEY）
openssl rand -hex 32
```

编辑 `.env`，至少修改 `ADMIN_PASSWORD` 与 `MASTER_KEY`；如果目标 New API 的 Docker 网络名称不是 `new-api_new-api-network`，请同步修改 `docker-compose.yml` 底部的外部网络名。

```bash
# 4. 构建并后台启动
docker compose up -d --build

# 5. 验证健康状态
curl http://127.0.0.1:3010/api/v1/health
```

启动后访问 `http://<服务器IP>:3010` 登录控制台（生产环境建议通过 1Panel OpenResty / Nginx 反向代理套 HTTPS，并将端口限制为 `127.0.0.1:3010:3010`）。

---

### 方式 B：异地独立服务器部署（内置 SSH 隧道）

适用于将 `NewAPI-Sync-Hub` 部署在另一台独立云服务器，远程管理目标 New API 实例：

```bash
git clone https://github.com/aini123152011/newapi-sync-hub.git
cd newapi-sync-hub
cp .env.example .env
# 编辑 .env，设置强密码 ADMIN_PASSWORD 与随机 MASTER_KEY
docker compose -f docker-compose.standalone.yml up -d --build
```

登录控制台后，进入 **调度与系统设置**：
1. **目标站地址**填写目标 New API 的公网 HTTPS 域名；
2. **目标 PostgreSQL 连接串**支持直接填写远端容器名（例如 `postgresql://root:password@new-api-postgres:5432/new-api`）；
3. 勾选 **「跨服务器部署：启用内置 SSH 隧道连接目标 PostgreSQL」**，填入目标服务器 SSH 地址、端口与密码或 PEM 私钥；
4. 点击 **「保存并实测三方连通性」**，即可在目标机不开放 5432 端口的前提下完成数据库维护与性能指标回写。

---

## 环境变量说明

| 变量名 | 默认值 | 必填 | 说明 |
| :--- | :--- | :---: | :--- |
| `SYNC_HUB_PORT` | `3010` | 否 | 宿主机映射端口 |
| `TZ` | `Asia/Shanghai` | 否 | 容器时区（影响 Cron 调度与日志时间） |
| `ADMIN_USERNAME` | `admin` | 否 | 控制台管理员用户名 |
| `ADMIN_PASSWORD` | `change_this_strong_password` | **是** | 控制台管理员登录密码（务必修改为强密码） |
| `MASTER_KEY` | — | **是** | AES-256-GCM 加密主密钥（建议 `openssl rand -hex 32` 生成，修改后会导致已加密凭据需重新填写） |
| `DEFAULT_UPSTREAM_URL` | `https://upstream.example.com` | 否 | 首次初始化预置的上游 New API 地址（可在 Web 修改） |
| `DEFAULT_UPSTREAM_USER` | 空 | 否 | 首次初始化预置的上游登录账号 |
| `DEFAULT_UPSTREAM_PASS` | 空 | 否 | 首次初始化预置的上游登录密码 |
| `DEFAULT_LOCAL_API_URL` | `http://new-api:3000` | 否 | 首次初始化预置的目标站地址 |
| `DEFAULT_LOCAL_ADMIN_USER` | `admin` | 否 | 首次初始化预置的目标站 Root 管理员用户名 |
| `DEFAULT_LOCAL_ADMIN_PASS` | 空 | 否 | 首次初始化预置的目标站 Root 管理员密码 |
| `DEFAULT_LOCAL_PG_DSN` | 空 | 否 | 首次初始化预置的目标 PostgreSQL 连接串 |

> 所有在 Web 控制台修改的配置均持久化在 `./data/sync-hub.db` 中；环境变量中的 `DEFAULT_*` 仅在首次启动初始化空库时读取。

---

## 首次使用指南

1. **配置连接凭据**：进入 **「调度与系统设置」**，填写上游账号密码（或 PAT）、目标站管理员密码（或 PAT）及目标 PostgreSQL 连接串，点击 **「保存并实测三方连通性」** 确认三项全绿。
2. **设定加价与分组策略**：进入 **「分组加价工作室」**，调整全局加价乘数、各分组独立策略、模型黑名单及单分组独立上游地址覆盖并保存。
3. **执行 Dry-Run 预演**：进入 **「总览监控台」**，先点击 **「差异预演 (Dry-Run)」** 检查即将新增/更新/删除的渠道、令牌与倍率变更明细，确认无误（如有自建保留渠道，先在设置页加入**受保护渠道白名单**）。
4. **启动正式同步**：点击 **「立即同步」**，观察底部实时日志流直至完成；之后后台将按设定的 Cron 周期自动增量维护。

---

## 告警通知配置

在 **「调度与系统设置 → Webhook 告警推送地址」** 中配置后，系统会在同步出现变更、触发防误删熔断、同步异常或上游余额低于预警线时自动推送消息，支持点 **「测试推送」** 即时验证：

| 渠道 | 填写格式 | 说明 |
| :--- | :--- | :--- |
| **Server酱 Turbo** | `https://sctapi.ftqq.com/SCTxxx.send` 或直接填 `SCTxxx` | 自动按 `title` + `desp`（Markdown）推送并校验业务返回码 |
| **Server酱³** | `https://{uid}.push.ft07.com/send/sctp{uid}txxx.send` 或直接填 `sctp{uid}txxx` | 自动识别 UID 并补全官方推送端点 |
| **飞书机器人** | `https://open.feishu.cn/open-apis/bot/v2/hook/...` | 自动适配 `msg_type: text` |
| **钉钉机器人** | `https://oapi.dingtalk.com/robot/send?access_token=...` | 自动适配 `msgtype: text` |
| **企业微信机器人** | `https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...` | 自动适配 `msgtype: text` |
| **通用 Webhook** | 任意自定义 `http(s)://` 地址 | 发送标准 JSON：`{ title, message, text, timestamp }` |

---

## 安全设计与风控护栏

- **静态凭据加密**：所有上游/目标站密码、PAT 令牌、PostgreSQL DSN、SSH 密码与 PEM 私钥均通过 `MASTER_KEY` 派生的 **AES-256-GCM** 加密存储，接口响应严格脱敏，永不向前端回传明文。
- **防误删熔断阈值**：若上游接口异常导致返回模型数量低于设定阈值（默认 `10`），系统立即中止同步并发送熔断告警，防止误删目标站存量渠道与令牌。
- **价格暴涨检测与低余额预警**：单模型价格较上次同步暴涨超过设定倍数，或上游账户余额低于预警线时自动记录并推送告警。
- **同步前快照回滚**：每次正式同步前自动保存覆盖前的目标站核心 Options 与渠道快照，可在 **「审计与快照」** 页面一键回滚。

---

## 常见问题 (FAQ)

**Q1：生图或长耗时模型走 Cloudflare 代理经常报 `524 Timeout` 怎么办？**  
A：有两段链路需要注意：
1. **同步站 → 上游**：在 **分组加价工作室** 展开对应生图分组，将「独立上游地址覆盖」设为上游提供的直连域名（绕过 CF 代理）；
2. **用户 → 你的站点**：建议为自己的 New API 额外绑定一个**灰云直连子域名**（如 `img.yourdomain.com`，Nginx 对应 `/v1/`、`/v1beta/` 路径将 `proxy_read_timeout` 设为 `600s` 并关闭 `proxy_buffering`）专供生图业务使用。

**Q2：本地开发如何编译运行？**  
```bash
# 1. 编译前端静态资源（供 Go embed 打包）
cd frontend && npm install && npm run build && cd ..

# 2. 运行后端单测与本地启动
go test ./...
go run ./cmd/server
```

**Q3：目标站已有的自建渠道不想被自动清理怎么办？**  
A：在 **「调度与系统设置 → 受保护不被删除的渠道白名单」** 中勾选对应渠道 ID 并保存，同步引擎将始终跳过白名单渠道。

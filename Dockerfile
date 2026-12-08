# ==============================================================================
# NewAPI-Sync-Hub 多阶段一体化生产镜像构建文件
# 阶段 1：使用 Node.js 22 编译 React 19 + TypeScript + Tailwind 前端静态资源
# 阶段 2：使用 Go 1.23 将前端产物通过 embed.FS 静态内嵌编译为纯静态单二进制程序
# 阶段 3：基于轻量 Alpine 运行时交付（含时区与根证书，镜像体积约 25MB）
# ==============================================================================

FROM node:22-alpine AS frontend-builder
WORKDIR /build/frontend
COPY frontend/package*.json ./
RUN npm install
COPY frontend/ ./
RUN npm run build

FROM golang:alpine AS backend-builder
WORKDIR /build
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY . ./
COPY --from=frontend-builder /build/frontend/dist ./frontend/dist
RUN go build -trimpath -ldflags="-s -w" -o /out/newapi-sync-hub ./cmd/server

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata wget
WORKDIR /app
COPY --from=backend-builder /out/newapi-sync-hub /app/newapi-sync-hub
RUN mkdir -p /app/data
VOLUME ["/app/data"]
EXPOSE 3010

ENTRYPOINT ["/app/newapi-sync-hub"]

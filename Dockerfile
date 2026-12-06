# 多阶段构建 Dockerfile for IoT Gateway

# 阶段1: 构建前端（vite 7 需要 Node 20.19+；产物与架构无关，在构建机架构上执行）
FROM --platform=$BUILDPLATFORM node:22-alpine AS frontend-builder

WORKDIR /app/frontend

# 复制前端依赖文件
COPY web/frontend/package*.json ./

# 安装依赖（构建需要 devDependencies 中的 vite/typescript）
RUN npm ci

# 复制前端源代码
COPY web/frontend/ .

# 构建前端
RUN npm run build

# 阶段2: 构建后端
# 在构建机架构上交叉编译到目标架构，避免在 QEMU 中编译
FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS backend-builder

# 安装必要的包
RUN apk add --no-cache git ca-certificates tzdata

WORKDIR /app

# 复制 Go 模块文件
COPY go.mod go.sum ./

# 下载依赖
RUN go mod download

# 复制源代码
COPY . .

# 复制前端构建结果
COPY --from=frontend-builder /app/frontend/dist ./web/frontend/dist

# 构建应用
ARG TARGETARCH
ARG VERSION=development
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build \
    -ldflags "-X github.com/y001j/IoT_Gateway/v3/internal/core.BuildVersion=$VERSION" \
    -o gateway ./cmd/gateway

# 阶段3: 运行环境
FROM alpine:latest

# 安装必要的包
RUN apk --no-cache add ca-certificates tzdata

WORKDIR /app

# 创建非root用户
RUN addgroup -g 1001 -S iot && \
    adduser -S -D -H -u 1001 -h /app -s /sbin/nologin -G iot -g iot iot

# 复制二进制文件
COPY --from=backend-builder /app/gateway .

# 复制配置文件（运行时可用 -v ./config.yaml:/app/config.yaml 覆盖）
COPY --from=backend-builder /app/config.yaml ./config.yaml

# 前端构建产物：网关不提供静态页面，可由 Nginx 等托管（见 README 的部署说明）
COPY --from=backend-builder /app/web/frontend/dist ./web/frontend/dist

# 复制规则文件
COPY --from=backend-builder /app/rules ./rules

# 创建必要的目录
RUN mkdir -p logs data plugins && \
    chown -R iot:iot /app

# 切换到非root用户
USER iot

# 暴露端口
EXPOSE 8080 8081

# 健康检查
HEALTHCHECK --interval=30s --timeout=10s --start-period=60s --retries=3 \
    CMD wget --no-verbose --tries=1 --spider http://localhost:8080/health || exit 1

# 启动命令
CMD ["./gateway", "-config", "config.yaml"]
# 多阶段构建 Dockerfile - 生产优化版本

# ============================================
# 阶段 1: 构建 Go 应用
# ============================================
FROM golang:1.25-alpine AS go-builder

WORKDIR /build

# 安装构建依赖
RUN apk add --no-cache git

# 复制 go mod 文件并下载依赖 (利用 Docker 缓存)
COPY go.mod go.sum ./
RUN go mod download

# 复制源代码
COPY cmd ./cmd
COPY internal ./internal

# 编译 Go 应用 (静态链接,优化体积)
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -ldflags="-s -w -extldflags '-static'" \
    -o zhulink ./cmd/server

# ============================================
# 阶段 2: 最终运行镜像
# ============================================
FROM alpine:latest

# 安装运行时依赖
RUN apk add --no-cache ca-certificates tzdata && \
    cp /usr/share/zoneinfo/Asia/Shanghai /etc/localtime && \
    echo "Asia/Shanghai" > /etc/timezone

WORKDIR /app

# 从构建阶段复制编译好的二进制文件
COPY --from=go-builder /build/zhulink .

# 复制静态资源（css、img、js、robots.txt、ads.txt 等）；样式表由模板直接内联进页面
COPY web/static ./web/static

# 复制模板文件
COPY web/templates ./web/templates

# 创建非 root 用户运行应用
RUN addgroup -g 1000 appuser && \
    adduser -D -u 1000 -G appuser appuser && \
    chown -R appuser:appuser /app

USER appuser

# 暴露端口
EXPOSE 32919

# 健康检查
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD wget --no-verbose --tries=1 --spider http://localhost:32919/ || exit 1

# 启动应用
CMD ["./zhulink"]

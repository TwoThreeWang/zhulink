.PHONY: dev build run-server setup clean icons

# 开发模式 (热重载)。样式在 web/static/css/*.css，直接编辑，重启服务后生效
dev:
	make run-server

# 生产构建
build:
	@echo "Building Go binary..."
	go build -ldflags="-s -w" -o zhulink ./cmd/server
	@echo "Build complete! Binary: ./zhulink"

# 重新生成图标 sprite（模板里新增 #i-xxx 图标后运行）
icons:
	node scripts/gen-icons.mjs

# 运行开发服务器
run-server:
	@if command -v air > /dev/null; then \
		air; \
	else \
		echo "Air not found in PATH. Try 'make setup' or 'go run ./cmd/server'"; \
		go run ./cmd/server; \
	fi

# 安装开发工具
setup:
	go install github.com/air-verse/air@latest
	npm install

# 清理构建产物
clean:
	rm -f zhulink tmp/main
	@echo "Clean complete!"


SHELL := /bin/bash
PLUGINS := autosignin doubanrankplus embyusermanager feishuwebhook ranksubscribe seedcleaner smartrename wechatforward
UNRAID_HOST ?= unraid
UNRAID_CONFIG_DIR ?= /mnt/user/appdata/moviepilot-neo/config
MP_NEO_BIN ?= ../moviepilot-neo-go/bin/mp-neo

.PHONY: help test test-race vet build-ui build-linux unraid-hot-plugins pack

help:
	@echo "MoviePilot-Neo-Go 官方插件仓构建目标："
	@echo "  make vet                - Go 静态检查"
	@echo "  make test               - 运行全部插件单元测试"
	@echo "  make test-race          - 运行全部插件 -race 竞态测试"
	@echo "  make build-ui           - 构建全部插件前端 ESM UI (index.mjs)"
	@echo "  make build-linux        - 交叉编译全部插件 (linux/amd64) 及 UI"
	@echo "  make unraid-hot-plugins - 秒级热推全部官方插件至 Unraid 生产容器"
	@echo "  make pack               - 本地使用 mp-neo plugin pack 打包四架构产物并签名"

vet:
	CGO_ENABLED=0 go vet ./...

test:
	CGO_ENABLED=0 go test -count=1 ./...

test-race:
	CGO_ENABLED=1 go test -race -count=1 ./...

build-ui:
	@for p in $(PLUGINS); do \
		echo "[ui] building plugins/$$p/ui ..."; \
		(cd "plugins/$$p/ui" && npm run build) || exit 1; \
	done

build-linux: build-ui
	@mkdir -p bin/plugins-linux-amd64/AutoSignIn bin/plugins-linux-amd64/DoubanRankPlus bin/plugins-linux-amd64/EmbyUserManager bin/plugins-linux-amd64/FeishuWebhook bin/plugins-linux-amd64/RankSubscribe bin/plugins-linux-amd64/SeedCleaner bin/plugins-linux-amd64/SmartRename bin/plugins-linux-amd64/WeChatForward
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o bin/plugins-linux-amd64/AutoSignIn/autosignin ./plugins/autosignin
	cp plugins/autosignin/manifest.yaml plugins/autosignin/icon.png bin/plugins-linux-amd64/AutoSignIn/
	rm -rf bin/plugins-linux-amd64/AutoSignIn/ui/dist && mkdir -p bin/plugins-linux-amd64/AutoSignIn/ui && cp -R plugins/autosignin/ui/dist bin/plugins-linux-amd64/AutoSignIn/ui/
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o bin/plugins-linux-amd64/DoubanRankPlus/doubanrankplus ./plugins/doubanrankplus
	cp plugins/doubanrankplus/manifest.yaml plugins/doubanrankplus/icon.png bin/plugins-linux-amd64/DoubanRankPlus/
	rm -rf bin/plugins-linux-amd64/DoubanRankPlus/ui/dist && mkdir -p bin/plugins-linux-amd64/DoubanRankPlus/ui && cp -R plugins/doubanrankplus/ui/dist bin/plugins-linux-amd64/DoubanRankPlus/ui/
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o bin/plugins-linux-amd64/EmbyUserManager/embyusermanager ./plugins/embyusermanager
	cp plugins/embyusermanager/manifest.yaml bin/plugins-linux-amd64/EmbyUserManager/
	rm -rf bin/plugins-linux-amd64/EmbyUserManager/ui/dist && mkdir -p bin/plugins-linux-amd64/EmbyUserManager/ui && cp -R plugins/embyusermanager/ui/dist bin/plugins-linux-amd64/EmbyUserManager/ui/
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o bin/plugins-linux-amd64/FeishuWebhook/feishuwebhook ./plugins/feishuwebhook
	cp plugins/feishuwebhook/manifest.yaml plugins/feishuwebhook/icon.png bin/plugins-linux-amd64/FeishuWebhook/
	rm -rf bin/plugins-linux-amd64/FeishuWebhook/ui/dist && mkdir -p bin/plugins-linux-amd64/FeishuWebhook/ui && cp -R plugins/feishuwebhook/ui/dist bin/plugins-linux-amd64/FeishuWebhook/ui/
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o bin/plugins-linux-amd64/RankSubscribe/ranksubscribe ./plugins/ranksubscribe
	cp plugins/ranksubscribe/manifest.yaml bin/plugins-linux-amd64/RankSubscribe/
	rm -rf bin/plugins-linux-amd64/RankSubscribe/ui/dist && mkdir -p bin/plugins-linux-amd64/RankSubscribe/ui && cp -R plugins/ranksubscribe/ui/dist bin/plugins-linux-amd64/RankSubscribe/ui/
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o bin/plugins-linux-amd64/SeedCleaner/seedcleaner ./plugins/seedcleaner
	cp plugins/seedcleaner/manifest.yaml bin/plugins-linux-amd64/SeedCleaner/
	rm -rf bin/plugins-linux-amd64/SeedCleaner/ui/dist && mkdir -p bin/plugins-linux-amd64/SeedCleaner/ui && cp -R plugins/seedcleaner/ui/dist bin/plugins-linux-amd64/SeedCleaner/ui/
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o bin/plugins-linux-amd64/SmartRename/smartrename ./plugins/smartrename
	cp plugins/smartrename/manifest.yaml plugins/smartrename/icon.png bin/plugins-linux-amd64/SmartRename/
	rm -rf bin/plugins-linux-amd64/SmartRename/ui/dist && mkdir -p bin/plugins-linux-amd64/SmartRename/ui && cp -R plugins/smartrename/ui/dist bin/plugins-linux-amd64/SmartRename/ui/
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o bin/plugins-linux-amd64/WeChatForward/wechatforward ./plugins/wechatforward
	cp plugins/wechatforward/manifest.yaml plugins/wechatforward/icon.png bin/plugins-linux-amd64/WeChatForward/
	rm -rf bin/plugins-linux-amd64/WeChatForward/ui/dist && mkdir -p bin/plugins-linux-amd64/WeChatForward/ui && cp -R plugins/wechatforward/ui/dist bin/plugins-linux-amd64/WeChatForward/ui/

unraid-hot-plugins: build-linux
	@echo "[unraid-hot-plugins] 正在同步 8 款官方插件至 $(UNRAID_HOST):$(UNRAID_CONFIG_DIR)/plugins/..."
	@tar -C bin/plugins-linux-amd64 -cf - . | ssh $(UNRAID_HOST) 'set -e; tar -C $(UNRAID_CONFIG_DIR)/plugins -xf - && chown -R 99:100 $(UNRAID_CONFIG_DIR)/plugins/AutoSignIn $(UNRAID_CONFIG_DIR)/plugins/DoubanRankPlus $(UNRAID_CONFIG_DIR)/plugins/EmbyUserManager $(UNRAID_CONFIG_DIR)/plugins/FeishuWebhook $(UNRAID_CONFIG_DIR)/plugins/RankSubscribe $(UNRAID_CONFIG_DIR)/plugins/SeedCleaner $(UNRAID_CONFIG_DIR)/plugins/SmartRename $(UNRAID_CONFIG_DIR)/plugins/WeChatForward 2>/dev/null || true'
	@echo "[unraid-hot-plugins] 同步完成（在插件页重载或重启容器即生效）"

pack: build-ui
	@test -x "$(MP_NEO_BIN)" || (echo "缺少 mp-neo 打包工具: $(MP_NEO_BIN)，请在主仓执行 make build" >&2; exit 1)
	@test -f "$${HOME}/.config/moviepilot-neo/official-registry.ed25519" || (echo "缺少 Ed25519 私钥 ~/.config/moviepilot-neo/official-registry.ed25519" >&2; exit 1)
	@rm -rf dist && mkdir -p dist
	@for p in $(PLUGINS); do \
		"$(MP_NEO_BIN)" plugin pack \
			--out dist \
			--targets "linux/amd64,linux/arm64,linux/arm/v7,darwin/arm64" \
			--base-url "https://github.com/4Nest/moviepilot-neo-go-plugins/releases/download/plugins-dist" \
			--registry registry.json \
			--registry-name "MoviePilot 官方插件源" \
			--sign-key "$${HOME}/.config/moviepilot-neo/official-registry.ed25519" \
			"plugins/$$p" || exit 1; \
	done

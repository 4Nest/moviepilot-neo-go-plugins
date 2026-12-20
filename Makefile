SHELL := /bin/bash
UNRAID_HOST ?= unraid
UNRAID_CONFIG_DIR ?= /mnt/user/appdata/moviepilot-neo/config
CORE_REPO_DIR ?= ../moviepilot-neo-go
MP_PACK_BIN ?= $(CORE_REPO_DIR)/bin/mp-plugin-pack
MP_NEO_BIN ?= $(CORE_REPO_DIR)/bin/mp-neo

.PHONY: help list test test-race vet build-ui build-linux unraid-hot-plugins pack

help:
	@echo "MoviePilot-Neo-Go 官方插件仓构建目标（自动扫描 plugins/*/manifest.yaml）："
	@echo "  make list               - 列出自动发现的全部官方插件"
	@echo "  make vet                - Go 静态检查"
	@echo "  make test               - 运行全部插件单元测试"
	@echo "  make test-race          - 运行全部插件 -race 竞态测试"
	@echo "  make build-ui           - 构建全部插件自包含前端 ESM UI (index.mjs + style.css)"
	@echo "  make build-linux        - 交叉编译全部插件 (linux/amd64) 及 UI"
	@echo "  make unraid-hot-plugins - 秒级热推全部官方插件至 Unraid 生产容器"
	@echo "  make pack               - 本地使用轻量 mp-plugin-pack 打包四架构产物并签名"

list:
	@python3 scripts/discover_plugins.py --format tsv

vet:
	CGO_ENABLED=0 go vet ./...

test:
	CGO_ENABLED=0 go test -count=1 ./...

test-race:
	CGO_ENABLED=1 go test -race -count=1 ./...

build-ui:
	@set -euo pipefail; \
	ui_dirs="$$(python3 scripts/discover_plugins.py --format ui-dirs)"; \
	for p in $$ui_dirs; do \
		echo "[ui] building plugins/$$p/ui ..."; \
		(cd "plugins/$$p/ui" && npm run build) || exit 1; \
	done

build-linux: build-ui
	@set -euo pipefail; \
	rows="$$(python3 scripts/discover_plugins.py --format tsv)"; \
	rm -rf bin/plugins-linux-amd64 && mkdir -p bin/plugins-linux-amd64; \
	while IFS=$$'\t' read -r dir id bin icon has_ui; do \
		[ -n "$$dir" ] || continue; \
		out="bin/plugins-linux-amd64/$$id"; \
		mkdir -p "$$out/$$(dirname "$$bin")"; \
		echo "[build] $$id (plugins/$$dir -> $$bin)"; \
		CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o "$$out/$$bin" "./plugins/$$dir"; \
		cp "plugins/$$dir/manifest.yaml" "$$out/"; \
		if [ "$$icon" != "-" ] && [ -f "plugins/$$dir/$$icon" ]; then \
			mkdir -p "$$out/$$(dirname "$$icon")"; \
			cp "plugins/$$dir/$$icon" "$$out/$$icon"; \
		fi; \
		if [ "$$has_ui" = "1" ] && [ -d "plugins/$$dir/ui/dist" ]; then \
			rm -rf "$$out/ui/dist" && mkdir -p "$$out/ui" && cp -R "plugins/$$dir/ui/dist" "$$out/ui/"; \
		fi; \
	done <<< "$$rows"

unraid-hot-plugins: build-linux
	@set -euo pipefail; \
	rows="$$(python3 scripts/discover_plugins.py --format tsv)"; \
	ids="$$(awk -F'\t' '{printf "%s ", $$2}' <<< "$$rows")"; \
	echo "[unraid-hot-plugins] 正在同步官方插件 ($$ids) 至 $(UNRAID_HOST):$(UNRAID_CONFIG_DIR)/plugins/..."; \
	COPYFILE_DISABLE=1 tar -C bin/plugins-linux-amd64 -cf - . | ssh $(UNRAID_HOST) "set -e; mkdir -p '$(UNRAID_CONFIG_DIR)/plugins' && tar -C '$(UNRAID_CONFIG_DIR)/plugins' -xf - && for id in $$ids; do chown -R 99:100 '$(UNRAID_CONFIG_DIR)/plugins/'\"$$id\" 2>/dev/null || true; done"; \
	echo "[unraid-hot-plugins] 同步完成（在插件页重载或重启容器即生效）"

pack: build-ui
	@set -euo pipefail; \
	PACKER=""; \
	USE_VERIFY_FLAG=""; \
	if [ -x "$(MP_PACK_BIN)" ]; then \
		PACKER="$(MP_PACK_BIN)"; \
		USE_VERIFY_FLAG="--verify-official-key"; \
	elif [ -d "$(CORE_REPO_DIR)/cmd/mp-plugin-pack" ]; then \
		TARGET_BIN="$$(cd "$(CORE_REPO_DIR)" && pwd)/bin/mp-plugin-pack"; \
		echo "[pack] 编译轻量打包工具 $$TARGET_BIN..."; \
		(cd "$(CORE_REPO_DIR)" && CGO_ENABLED=0 go build -trimpath -o "$$TARGET_BIN" ./cmd/mp-plugin-pack); \
		PACKER="$$TARGET_BIN"; \
		USE_VERIFY_FLAG="--verify-official-key"; \
	elif [ -x "$(MP_NEO_BIN)" ]; then \
		PACKER="$(MP_NEO_BIN)"; \
	else \
		echo "缺少打包工具: $(MP_PACK_BIN) 或 $(MP_NEO_BIN)，请先在主仓执行 make build-plugin-pack" >&2; \
		exit 1; \
	fi; \
	KEY_PATH="$${HOME}/.config/moviepilot-neo/official-registry.ed25519"; \
	test -f "$$KEY_PATH" || (echo "缺少 Ed25519 私钥 $$KEY_PATH" >&2; exit 1); \
	plugins_list="$$(python3 scripts/discover_plugins.py --format lines)"; \
	rm -rf dist && mkdir -p dist; \
	for p in $$plugins_list; do \
		"$$PACKER" plugin pack \
			--out dist \
			--targets "linux/amd64,linux/arm64,linux/arm/v7,darwin/arm64" \
			--base-url "https://github.com/4Nest/moviepilot-neo-go-plugins/releases/download/plugins-dist" \
			--registry registry.json \
			--registry-name "MoviePilot 官方插件源" \
			--sign-key "$$KEY_PATH" \
			$$USE_VERIFY_FLAG \
			"plugins/$$p" || exit 1; \
	done

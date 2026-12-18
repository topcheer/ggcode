BINARY  := bin/ggcode
PKG     := github.com/topcheer/ggcode/cmd/ggcode
INSTALLER_PKG := github.com/topcheer/ggcode/cmd/ggcode-installer

.PHONY: build build-all build-desktop-wails webui-sync-artifacts test lint verify-ci ci knight-eval install install-installer install-git-hooks clean store-deploy store-deploy-ios store-deploy-android store-version store-screenshots sync-model-caps

TAGS := goolm

build:
	go build -tags "$(TAGS)" -o $(BINARY) ./cmd/ggcode

# 一站式构建:前端制品 + Go 二进制(dist/assets 已入库;前端变更时跑本 target 刷新产物并入库)
build-all: webui-build webui-sync-artifacts build

# dist/assets 被 .gitignore dist/ 挡住,制品入库需显式 force-add(流程可重放,避免漏文件)
webui-sync-artifacts:
	git add -f internal/webui/dist/assets/

# WebUI 前端构建:web/ → internal/webui/dist (go:embed 嵌入)
webui-build:
	cd web && pnpm install --frozen-lockfile --prefer-offline && pnpm run build

webui-dev:
	cd web && pnpm install --prefer-offline && pnpm run dev

build-desktop-wails:
	cd desktop/ggcode-desktop-wails && wails build -tags "$(TAGS)" -clean

test:
	# GOMEMLIMIT + GOGC prevent OOM kills on shared/CI machines with limited RAM.
	# -p 1 compiles one test binary at a time; -parallel 1 runs one test func at a time.
	# 2GiB limit gives headroom for large packages (agent, a2a) on shared machines.
	# Legacy internal/tui is kept as a reference implementation; default UI tests are tui2.
	@pkgs="$$(go list -tags "$(TAGS)" ./... | grep -v -E '/internal/tui($$|/)')"; \
	GOMEMLIMIT=2GiB GOGC=50 go test -tags "$(TAGS)" -p 1 -parallel 1 -timeout 600s $$pkgs

lint:
	go vet -tags "$(TAGS)" ./...

verify-ci:
	./scripts/dev/verify-ci.sh

## ci is an alias for verify-ci, used by harness verification
ci: verify-ci

## sync-model-caps regenerates the static model capability database
## (internal/config/context_window.go + vendor_defaults.go) from models.dev
## (api.json, MIT). Single source since v1.3.234 - replaced the old
## charmbracelet/catwalk fetch + OpenRouter fallback. Run it any time; it is
## also a required pre-release step (docs/release-process.md §3.3) and runs
## weekly via .github/workflows/model-caps-sync.yml. Needs network access.
sync-model-caps:
	go run scripts/sync-model-caps.go
	# #5241: regen must format with the go.mod-pinned toolchain — bare
	# gofmt uses the machine default (e.g. 1.27.3) and re-introduces the
	# formatting skew the pinned hooks then reject.
	./scripts/dev/gofmt-pinned.sh -w internal/config/context_window.go internal/config/vendor_defaults.go
	@go build -tags "$(TAGS)" ./internal/config/ || (echo "sync-model-caps: generated code failed to build" && exit 1)
	@echo "sync-model-caps: done. Review 'git diff internal/config/' and include it in your commit."

knight-eval:
	./scripts/dev/knight-eval.sh

# r358: deterministic eval-harness integrity gate (task templates + scoring
# formula smoke). Zero-LLM, CI-safe; the real LLM eval stays on knight-eval.
eval-check:
	python3 scripts/eval/validate_tasks.py

install:
	go install -tags "$(TAGS)" $(PKG)

install-installer:
	go install $(INSTALLER_PKG)

install-git-hooks:
	git config core.hooksPath .githooks
	chmod +x .githooks/pre-commit scripts/dev/verify-ci.sh

clean:
	rm -rf bin/

# ── Mobile App Store Deployment ──────────────────────
# Usage:
#   make store-deploy                     # Both platforms, auto version from git tag
#   make store-deploy-ios                 # iOS only
#   make store-deploy-android             # Android only
#   make store-deploy VERSION=1.4.0       # Bump version, deploy both
#   make store-version                    # Show current version
#   make store-tag                        # Create git tag for current version

store-deploy:
	cd mobile/flutter && bash scripts/store_deploy.sh $(VERSION)

store-deploy-ios:
	cd mobile/flutter && bash scripts/store_deploy.sh ios

store-deploy-android:
	cd mobile/flutter && bash scripts/store_deploy.sh android

store-version:
	cd mobile/flutter && bash scripts/store_deploy.sh --current

store-tag:
	cd mobile/flutter && bash scripts/store_deploy.sh --tag

store-release:
	cd mobile/flutter && bash scripts/store_deploy.sh --release

# ---- container images (docker/Dockerfile, per-language tag matrix) ----
DOCKER_REGISTRY ?= topcheer
DOCKER_TAG ?= dev
# enterprise build-time knobs (all optional):
#   APT_MIRROR   e.g. https://mirrors.internal.com/ubuntu
#   GO_VERSION   official Go toolchain tarball version
#   GOARCH       amd64 | arm64
DOCKER_BUILD_ARGS ?=

define docker_build
	docker build --target $(1) -t $(DOCKER_REGISTRY)/ggcode:$(2) \
	  --build-arg APT_MIRROR="$(APT_MIRROR)" \
	  --build-arg GO_VERSION="$(GO_VERSION)" \
	  --build-arg GOARCH="$(GOARCH)" $(DOCKER_BUILD_ARGS) \
	  -f docker/Dockerfile .
endef

docker-build: docker-build-base docker-build-python docker-build-node docker-build-go docker-build-java docker-build-dotnet docker-build-web docker-build-full

docker-build-base:    ; $(call docker_build,base,base-$(DOCKER_TAG))
docker-build-python:  ; $(call docker_build,python,python-$(DOCKER_TAG))
docker-build-node:    ; $(call docker_build,node,node-$(DOCKER_TAG))
docker-build-go:      ; $(call docker_build,go,go-$(DOCKER_TAG))
docker-build-java:    ; $(call docker_build,java,java-$(DOCKER_TAG))
docker-build-dotnet:  ; $(call docker_build,dotnet,dotnet-$(DOCKER_TAG))
docker-build-web:     ; $(call docker_build,web,web-$(DOCKER_TAG))
docker-build-full:    ; $(call docker_build,full,full-$(DOCKER_TAG))

docker-smoke:
	docker run --rm $(DOCKER_REGISTRY)/ggcode:base-$(DOCKER_TAG) --version
	docker run --rm $(DOCKER_REGISTRY)/ggcode:base-$(DOCKER_TAG) id -u
	docker run --rm -e GGCODE_CA_DIR=/certs -v /tmp/fake-certs:/certs $(DOCKER_REGISTRY)/ggcode:base-$(DOCKER_TAG) echo CA-MOUNT-OK

.PHONY: docker-build docker-build-base docker-build-python docker-build-node docker-build-go docker-build-java docker-build-dotnet docker-build-web docker-build-full docker-smoke

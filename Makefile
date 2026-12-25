APP := tinyboard
VERSION ?= 1.1.1
# 优先使用 PATH 中的 go；若不存在则回退到工作目录内的 buildenv 工具链。
GO ?= $(shell command -v go 2>/dev/null || echo $(CURDIR)/buildenv/go/bin/go)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test race stress check fmt vet run clean sync-skill build-linux-amd64 build-linux-arm64 release

sync-skill:
	mkdir -p skill
	cp .trae/skills/tinyboard-api/SKILL.md skill/SKILL.md

build: sync-skill
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(APP) .

test:
	$(GO) test ./... -count=1

race:
	CGO_ENABLED=1 $(GO) test -race ./... -count=1

stress:
	TINYBOARD_STRESS=1 $(GO) test -run TestConcurrentStress -count=1 -v .

fmt:
	$(GO) fmt ./...

vet:
	$(GO) vet ./...

check: fmt vet test race build

run: build
	./$(APP)

build-linux-amd64: sync-skill
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o dist/$(APP)-linux-amd64 .

build-linux-arm64: sync-skill
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o dist/$(APP)-linux-arm64 .

release: build-linux-amd64 build-linux-arm64

clean:
	rm -rf $(APP) dist

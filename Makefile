export CGO_ENABLED := 0
export GOTOOLCHAIN := local
EXE := $(if $(filter Windows_NT,$(OS)),.exe)
COMMIT ?= $(shell git rev-parse HEAD)
BUILD_TIME ?= $(shell node -p "new Date().toISOString()")
VERSION_PKG := github.com/orbishub/orbishub/internal/version
VERSION_FLAG := $(if $(VERSION),-X $(VERSION_PKG).Version=$(VERSION))

.PHONY: build web test lint clean
build: web
	go build -trimpath -ldflags "-s -w $(VERSION_FLAG) -X $(VERSION_PKG).Commit=$(COMMIT) -X $(VERSION_PKG).BuildTime=$(BUILD_TIME)" -o bin/orbishub$(EXE) ./cmd/orbishub

web:
	pnpm --dir web install --frozen-lockfile
	pnpm --dir web build

web/dist/index.html:
	$(MAKE) web

test: web/dist/index.html
	go test -v ./...

lint: web/dist/index.html
	test -z "$$(gofmt -l cmd internal deploy web/embed.go)"
	go vet ./...

clean:
	node -e "for (const p of ['bin','web/dist']) require('fs').rmSync(p,{recursive:true,force:true})"

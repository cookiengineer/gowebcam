BINDIR      ?= bin
PI          ?= webcam
VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT      ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS     := -s -w \
	-X gowebcam/internal/version.Version=$(VERSION) \
	-X gowebcam/internal/version.Commit=$(COMMIT)
GOFLAGS     := -trimpath
BUILD_ENV   := CGO_ENABLED=0

.PHONY: all build build-arm64 test vet fmt clean install deploy

all: build

build:
	$(BUILD_ENV) go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BINDIR)/webcamd ./cmd/webcamd
	$(BUILD_ENV) go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BINDIR)/webcamctl ./cmd/webcamctl

build-arm64:
	GOOS=linux GOARCH=arm64 $(BUILD_ENV) go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BINDIR)/linux-arm64/webcamd ./cmd/webcamd
	GOOS=linux GOARCH=arm64 $(BUILD_ENV) go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BINDIR)/linux-arm64/webcamctl ./cmd/webcamctl

test:
	$(BUILD_ENV) go test ./...

vet:
	$(BUILD_ENV) go vet ./...

fmt:
	gofmt -w $$(find . -name '*.go' -not -path './bin/*')

clean:
	rm -rf $(BINDIR)

install: build
	install -m 0755 $(BINDIR)/webcamd /usr/local/bin/webcamd
	install -m 0755 $(BINDIR)/webcamctl /usr/local/bin/webcamctl

deploy: build-arm64
	ssh $(PI) 'mkdir -p /tmp/webcamd-deploy'
	scp $(BINDIR)/linux-arm64/webcamd $(BINDIR)/linux-arm64/webcamctl $(PI):/tmp/webcamd-deploy/
	@echo "binaries copied to $(PI):/tmp/webcamd-deploy"

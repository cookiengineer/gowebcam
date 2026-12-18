BINDIR      ?= bin
PI          ?= webcam
REMOTE      ?=
VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT      ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS     := -s -w \
	-X gowebcam/internal/version.Version=$(VERSION) \
	-X gowebcam/internal/version.Commit=$(COMMIT)
GOFLAGS     := -trimpath
BUILD_ENV   := CGO_ENABLED=0

.PHONY: all build build-arm64 test vet fmt clean install deploy install-remote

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

# Usage: make install-remote user@host[:port]
# The destination can also be passed with REMOTE=user@host[:port].
install-remote: build-arm64
	@dest="$(word 2,$(MAKECMDGOALS))"; \
	if [ -z "$$dest" ]; then dest="$(REMOTE)"; fi; \
	if [ -z "$$dest" ]; then \
		echo "usage: make install-remote user@host[:port]" >&2; \
		exit 2; \
	fi; \
	userhost="$$dest"; port=22; \
	case "$$dest" in \
		*:*) userhost="$${dest%:*}"; port="$${dest##*:}" ;; \
	esac; \
	case "$$port" in \
		''|*[!0-9]*) echo "invalid SSH port in $$dest" >&2; exit 2 ;; \
	esac; \
	ssh -p "$$port" "$$userhost" 'mkdir -p /tmp/webcamd-deploy'; \
	scp -P "$$port" $(BINDIR)/linux-arm64/webcamd $(BINDIR)/linux-arm64/webcamctl "$$userhost":/tmp/webcamd-deploy/; \
	ssh -t -p "$$port" "$$userhost" 'sudo install -m 0755 /tmp/webcamd-deploy/webcamd /usr/local/bin/webcamd && sudo install -m 0755 /tmp/webcamd-deploy/webcamctl /usr/local/bin/webcamctl && rm -rf /tmp/webcamd-deploy && sudo systemctl restart webcamd'

ifneq ($(filter install-remote,$(MAKECMDGOALS)),)
.DEFAULT:
	@:
endif

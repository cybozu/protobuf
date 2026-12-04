# Makefile for compiling protobuf files

# Tool versions
# aqua.yaml pins buf and the other CLI tools. protoc-gen-go follows
# google.golang.org/protobuf in go.mod. govulncheck is pinned here, and the
# update-go-deps skill updates it like any other dependency.
GOVULNCHECK_VERSION = v1.10.0
PROTOC_GEN_GO_VERSION := $(shell awk '/google.golang.org\/protobuf/ {print substr($$NF, 2)}' go.mod)

# Variables
PWD := $(shell pwd)
AQUA_PATH := $(shell ./scripts/setup-aqua.sh --path)
# A directory per version, so that updating google.golang.org/protobuf
# installs the matching protoc-gen-go.
PROTOC_GEN_GO_DIR = $(PWD)/bin/protoc-gen-go-v$(PROTOC_GEN_GO_VERSION)
PROTOC_GEN_GO = $(PROTOC_GEN_GO_DIR)/protoc-gen-go
RUN_BUF = PATH=$(AQUA_PATH):$(PROTOC_GEN_GO_DIR):$(PWD)/bin:$$PATH buf

help:
	@echo 'Available targets:'
	@echo '    all:             build everything.'
	@echo '    test:            run tests.'
	@echo '    vulncheck:       check the code for known vulnerabilities.'
	@echo '    setup:           install aqua and the CLI tools in aqua.yaml.'
	@echo '    clean:           remove downloaded files.'
	@echo '    check-generate:  test if the generated files are up-to-date or not.'
	@echo '    lint:            lint protobuf files.'
	@echo '    format:          format protobuf files.'
	@echo '    go:              generate Go code with protoc-gen-go.'
	@echo '    validate:        generate code for normalization/validation for Go.'
	@echo '    create-tag:      creates a new Git tag.'

.PHONY: setup
setup:
	./scripts/setup-aqua.sh

$(PROTOC_GEN_GO):
	mkdir -p $(PROTOC_GEN_GO_DIR)
	GOBIN=$(PROTOC_GEN_GO_DIR) go install google.golang.org/protobuf/cmd/protoc-gen-go@v$(PROTOC_GEN_GO_VERSION)

.PHONY: all
all:
	$(MAKE) format
	$(MAKE) go
	$(MAKE) validate

.PHONY: test
test:
	go test -count 1 -v ./...
	go vet ./...
	test -z $$(gofmt -s -l . | tee /dev/stderr)

.PHONY: vulncheck
vulncheck:
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

.PHONY: clean
clean:
	rm -rf bin dist

.PHONY: check-generate
check-generate:
	$(MAKE) all
	go mod tidy
	git diff --exit-code --name-only

.PHONY: lint
lint: setup
	$(RUN_BUF) lint

.PHONY: format
format: setup
	$(RUN_BUF) format -w

.PHONY: go
go: setup $(PROTOC_GEN_GO)
	$(RUN_BUF) generate --template buf.go.gen.yaml

# We build protoc-gen-go-cybozu-validate everytime to
# make sure it is up-to-date.
.PHONY: validate
validate: setup
	mkdir -p bin
	go build -o bin/protoc-gen-go-cybozu-validate ./cmd/protoc-gen-go-cybozu-validate
	$(RUN_BUF) generate --template buf.go-cybozu-validate.gen.yaml

.PHONY: create-tag
create-tag:
	./create-tag.sh

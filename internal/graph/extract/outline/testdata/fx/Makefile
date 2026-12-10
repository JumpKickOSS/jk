GO ?= go
VERSION := $(shell git describe)
include common.mk

.PHONY: all test
all: build test

build: $(wildcard *.go)
	$(GO) build -o bin/shop ./cmd/shop
	@./scripts/stamp.sh $(VERSION) $(SHOP_TOKEN)

test:
	$(GO) test ./...
# a comment
lint fmt:
	golangci-lint run

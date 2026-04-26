.PHONY: help test test-race lint format bench check clean dist-clean

.DEFAULT_GOAL := help

help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | sort | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  %-12s %s\n", $$1, $$2}'

test: ## Run tests with coverage
	go test ./... -cover

test-race: ## Run tests with race detector
	go test ./... -race -count=1

lint: ## Run golangci-lint
	golangci-lint run --max-same-issues 0 ./...

format: ## Run gofmt and prettier
	gofmt -w .
	npx prettier --write .

bench: ## Run benchmarks with memory stats
	go test -bench=. -benchmem -count=1 -run='^$$' ./...

check: format lint test-race ## Full CI gate: format + lint + test-race

clean: ## Clear test cache
	go clean -testcache

dist-clean: clean ## Remove all build artifacts
	rm -f cfsread-lz4
	go clean ./...

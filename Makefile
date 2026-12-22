export GOTOOLCHAIN := go1.26.12

GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0

.PHONY: check tidy fmt fmt-check lint test build generate golden

check: tidy fmt-check lint test build

tidy:
	go mod tidy -diff

fmt:
	$(GOLANGCI_LINT) fmt

fmt-check:
	$(GOLANGCI_LINT) fmt --diff

lint:
	$(GOLANGCI_LINT) run

test:
	go test -race -count=1 -timeout 20m ./...

build:
	go build -o /dev/null ./cmd/ghm

generate:
	go test -count=1 ./internal/commands -run '^TestREADMEListsEveryCommand$$' -args -update-readme

golden:
	go test -count=1 ./internal/commands ./internal/live -args -update-golden

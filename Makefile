GOLANGCI_LINT_VERSION := v2.16.0
GOVULNCHECK_VERSION := v1.11.0

.PHONY: format
format:
	gofmt -w -s .

.PHONY: test
test:
	./openapiclient/testdata/tls/create-certs.sh
	go test -v -race -timeout 3m -coverpkg=./... -coverprofile=coverage.out ./...

# Install golangci-lint tool to run lint locally. CI uses GOLANGCI_LINT_VERSION.
# https://golangci-lint.run/usage/install
.PHONY: lint
lint:
	golangci-lint run

.PHONY: lint-fix
lint-fix:
	golangci-lint run --fix

.PHONY: install-lint
install-lint:
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

# The generator is a separate module, so it must be checked separately.
.PHONY: vulncheck
vulncheck:
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...
	cd jsonschema/generator && GOWORK=off go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) .

.PHONY: build-jsonschema
build-jsonschema:
	./jsonschema/generator/build.sh


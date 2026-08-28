.PHONY: build install clean test test-integration test-all lint fmt generate check setup help \
        check-endpoints check-skills check-coverage docs playground playground-export

VERSION ?= dev
LDFLAGS := -ldflags "-X main.version=$(VERSION)"

# Go tools versions (use latest to match CI)
GOLANGCI_LINT_VERSION := latest

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | sort | awk 'BEGIN {FS = ":.*?## "}; {printf "\033[36m%-20s\033[0m %s\n", $$1, $$2}'

setup: ## Install development dependencies (linters, formatters, git hooks)
	@echo "Installing Go tools..."
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	go install golang.org/x/tools/cmd/goimports@latest
	go install mvdan.cc/gofumpt@latest
	@echo "Setting up git hooks..."
	@command -v lefthook >/dev/null || (echo "Install lefthook: brew install lefthook" && exit 1)
	lefthook install
	@echo "Setup complete!"

pre-commit-run: ## Run pre-commit hooks manually (full lint on all code)
	@echo "Running full lint on all code..."
	@golangci-lint run 2>&1 | grep -v "Failed to persist facts to cache" || (echo "Linting failed" && exit 1)
	@echo "Checking formatting..."
	@goimports -l . | grep . && (echo "Run 'make fmt' to fix formatting" && goimports -l . && exit 1) || exit 0
	@echo "Building..."
	@go build ./cmd/notte
	@echo "✓ All checks passed"

pre-push-run: ## Run pre-push hooks manually
	lefthook run pre-push

build: ## Build the CLI binary
	go build $(LDFLAGS) -o notte ./cmd/notte

install: ## Install the CLI to GOPATH/bin
	go install $(LDFLAGS) ./cmd/notte

clean: ## Remove build artifacts
	rm -f notte
	go clean

# bundle/ is its own Go module (so other modules can import it), and the root
# module's ./... does not reach into it. Targets that test or lint run it too.
test: ## Run unit tests
	cd bundle && go test -v -race -short ./...
	go test -v -race -short ./...

test-coverage: ## Run unit tests with coverage (one report per module)
	cd bundle && go test -v -race -short -coverprofile=coverage.out ./...
	cd bundle && go tool cover -html=coverage.out -o coverage.html
	go test -v -race -short -coverprofile=coverage.out ./...
	go tool cover -html=coverage.out -o coverage.html
	@echo "Coverage reports: coverage.html, bundle/coverage.html"

test-integration: ## Run integration tests (requires NOTTE_API_KEY)
	@if [ -z "$(NOTTE_API_KEY)" ]; then \
		echo "Error: NOTTE_API_KEY is required for integration tests"; \
		echo "Usage: NOTTE_API_KEY=your_key make test-integration"; \
		exit 1; \
	fi
	go test -v -tags=integration -timeout=20m ./tests/integration/...

test-parity: build ## Compare page observe with the Python SDK on a few live pages (requires NOTTE_API_KEY, Python 3.11+)
	@if [ -z "$(NOTTE_API_KEY)" ]; then \
		echo "Error: NOTTE_API_KEY is required for the parity check"; \
		exit 1; \
	fi
	python3 -m venv .parity-venv && .parity-venv/bin/pip install -q -r tests/parity/requirements.txt
	.parity-venv/bin/python -I -m unittest discover -s tests/parity
	.parity-venv/bin/python -I tests/parity/observe_parity.py --cli ./notte

test-all: test test-integration ## Run all tests (unit + integration)

lint: ## Run linters
	@golangci-lint run 2>&1 | grep -v "Failed to persist facts to cache" || true
	cd bundle && golangci-lint run

lint-fix: ## Run linters and fix issues
	golangci-lint run --fix
	cd bundle && golangci-lint run --fix

fmt: ## Format code
	goimports -w .
	gofumpt -w .

generate: ## Generate code (API client, etc.)
	./scripts/generate.sh

docs: ## Write the docs.notte.cc CLI reference to DOCS_OUT (default: ./cli-reference)
	go run ./scripts/gendocs -out "$(or $(DOCS_OUT),cli-reference)"

playground: ## Run the CLI playground at http://127.0.0.1:4173, rebuilding on save
	go run ./playground -addr "$(or $(PLAYGROUND_ADDR),127.0.0.1:4173)"

playground-export: ## Export the playground as a static site, with the CLI built for the browser (PLAYGROUND_DIR defaults to dist/playground)
	go run ./playground -export "$(or $(PLAYGROUND_DIR),dist/playground)"

check-endpoints: ## Fail if an API endpoint is neither reachable from a command nor recorded as skipped
	@go run ./scripts/checkcoverage -check endpoints -strict

check-skills: ## Fail if a command is undocumented in the notte-skills repository
	@go run ./scripts/checkcoverage -check skills -strict

check-coverage: check-endpoints check-skills ## Run both coverage guards

generate-stdlib: ## Regenerate the Python stdlib module list used by the bundler
	./scripts/gen-stdlib.sh

check: ## Verify generated code is up to date (fails if `make generate` would produce a diff)
	@echo "Checking for local changes in generated files..."
	@[ -z "$$(git status --porcelain -- internal/api/client.gen.go internal/api/property_names.gen.go 'internal/cmd/*_flags.gen.go')" ] || \
		(echo "Error: generated files have uncommitted local changes (including staged or untracked). Commit or stash them before running 'make check'." && exit 2)
	@echo "Running code generation..."
	@./scripts/generate.sh >/dev/null
	@echo "Checking for diffs in generated files..."
	@[ -z "$$(git status --porcelain -- internal/api/client.gen.go internal/api/property_names.gen.go 'internal/cmd/*_flags.gen.go')" ] || \
		(echo "Generated code is out of date. Run 'make generate' and commit the changes." && git status --short -- internal/api/client.gen.go internal/api/property_names.gen.go 'internal/cmd/*_flags.gen.go' && exit 1)
	@echo "✓ Generated code is up to date"

.DEFAULT_GOAL := build

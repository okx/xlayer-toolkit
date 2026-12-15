build-docker:
	docker compose build

run:
	docker compose down
	docker compose build
	rm -rf ./geth-data
	cp -R ./geth-data-archive ./geth-data
	docker compose up	-d
	docker compose logs -f replayor

initialize:
	mkdir -p secret
	openssl rand -hex 32 > secret/jwt
	$(MAKE) jwt-secret
.PHONY: initialize

# Generate ./jwt.txt (execution-client JWT secret) if it does not exist yet.
# The file is gitignored — never commit it or embed its value in tracked files.
# An existing secret is never overwritten.
jwt-secret:
	@if [ -s jwt.txt ]; then \
		echo "jwt.txt already exists — keeping existing secret"; \
	else \
		openssl rand -hex 32 > jwt.txt; \
		echo "Generated jwt.txt"; \
	fi
.PHONY: jwt-secret

build:
	go build ./cmd/replayor/main.go
.PHONY: build

build-multi-replayor:
	go build -o multi-replayor ./cmd/multi-replayor/main.go
.PHONY: build-multi-replayor

test:
	go test ./...
.PHONY: test

vet:
	go vet ./...
.PHONY: vet

fmt:
	gofmt -s -w .
.PHONY: fmt

check: lint fmt vet test build build-docker
.PHONY: check

lint:
	golangci-lint run -E goimports,sqlclosecheck,bodyclose,asciicheck,misspell,errorlint --timeout 5m -e "errors.As" -e "errors.Is" ./...
.PHONY: lint
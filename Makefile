SHELLCHECK_VERSION := v0.12.0

.PHONY: all
all: verify test build

.PHONY: build
build:
	go build -o bin/dnlab ./cmd/dnlab

.PHONY: test
test:
	go test ./... -race -count=1

.PHONY: verify
verify:
	test -z "$$(gofmt -l .)"
	go vet ./...
	git ls-files -z --cached --others --exclude-standard "*.sh" | xargs -0 docker run --rm \
		-v "$(CURDIR):/app" -w /app koalaman/shellcheck:$(SHELLCHECK_VERSION)

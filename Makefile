# VERSION comes from git (a tag, or the commit hash, plus -dirty for local
# changes) and falls back to "dev" outside a git checkout.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
# -s -w strips symbols and debug info for a smaller binary; -X stamps
# main.version, which --version prints.
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test vet fmt check clean

# build compiles ./checkip, stamped with VERSION.
build:
	go build -trimpath -ldflags '$(LDFLAGS)' -o checkip .

# test runs every package's tests.
test:
	go test ./...

# vet runs the Go static checks.
vet:
	go vet ./...

# Fails if any file is not gofmt-clean.
fmt:
	@out="$$(gofmt -l .)"; \
	if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

# check is the pre-commit gate: formatting, vet and tests.
check: fmt vet test

# clean removes the built binary.
clean:
	rm -f checkip

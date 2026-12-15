VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
GO_IMAGE := golang:1.27

.PHONY: test build run fmt docker-test clean

test:
	@test -z "$$(gofmt -l .)" || { echo "gofmt needed:"; gofmt -l .; exit 1; }
	go vet ./...
	go test -race -count=1 ./...

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o .bin/anvisd ./cmd/anvisd

run: build
	ANVIS_LISTEN=127.0.0.1:1600 ANVIS_LOG_LEVEL=debug ./.bin/anvisd

fmt:
	gofmt -w .

docker-test:
	docker run --rm -v "$(CURDIR)":/src -w /src -e GOCACHE=/tmp/gocache $(GO_IMAGE) \
		sh -c 'test -z "$$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./...'

clean:
	rm -rf .bin dist

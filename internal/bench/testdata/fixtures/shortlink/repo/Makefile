.PHONY: build test lint

build:
	go build -o bin/shortlinkd ./cmd/shortlinkd

test:
	go test ./...

lint:
	gofmt -l . | (! grep .)
	go vet ./...

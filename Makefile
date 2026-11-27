VERSION ?= dev
LDFLAGS := -X github.com/nemesis398/hlidskjalf/internal/version.Version=$(VERSION)

.PHONY: test fmt-check bench build

test:
	go vet ./... && go test -race ./...

fmt-check:
	@out=$$(gofmt -l $$(git ls-files '*.go')); if [ -n "$$out" ]; then echo "$$out"; exit 1; fi

bench:
	go test -run '^$$' -bench . ./...

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o hlidskjalf ./cmd/hlidskjalf

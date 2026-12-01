BINARY  := miniwiki
GOFLAGS := -trimpath -buildvcs=false
LDFLAGS := -s -w
GO      := CGO_ENABLED=0 go

.PHONY: all build run test race vet fmt clean dist

all: build

build:
	$(GO) build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BINARY) .

run:
	go run . -data ./data

test:
	go test ./...

race:
	go test -race ./...

vet:
	go vet ./...

fmt:
	gofmt -w *.go

clean:
	rm -rf $(BINARY) dist

dist:
	mkdir -p dist
	GOOS=linux   GOARCH=amd64 $(GO) build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/miniwiki-linux-amd64 .
	GOOS=linux   GOARCH=arm64 $(GO) build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/miniwiki-linux-arm64 .
	GOOS=darwin  GOARCH=arm64 $(GO) build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/miniwiki-darwin-arm64 .
	GOOS=windows GOARCH=amd64 $(GO) build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/miniwiki-windows-amd64.exe .

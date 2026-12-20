IMAGE ?= ark:$(shell cat VERSION)
ARCH ?= $(shell go env GOARCH)
.PHONY: demo build gen test image
demo:
	go run ./cmd/ark -demo
build:
	go build -trimpath -o bin/ark ./cmd/ark
gen:
	go generate ./docs
test:
	go test -race ./...
	go vet ./...
image:
	CGO_ENABLED=0 GOOS=linux GOARCH=$(ARCH) go build -trimpath -ldflags="-s -w" -o bin/ark-linux ./cmd/ark
	docker build --platform linux/$(ARCH) --build-arg BUILD=local -t $(IMAGE) .

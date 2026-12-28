.PHONY: build test package
build:
	mkdir -p dist
	CGO_ENABLED=0 go build -trimpath -o dist/proxyctl ./cmd/proxyctl
test:
	go vet ./...
	go test ./...
	bash tests/check-scripts.sh
package:
	bash scripts/package.sh "$(VERSION)"

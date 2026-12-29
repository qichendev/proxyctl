.PHONY: build package
build:
	mkdir -p dist
	CGO_ENABLED=0 go build -trimpath -o dist/proxyctl ./cmd/proxyctl
package:
	bash scripts/package.sh "$(VERSION)"

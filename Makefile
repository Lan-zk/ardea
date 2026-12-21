.PHONY: dev run head cli check check-cross

dev:
	tools/dev.sh

run:
	tools/dev.sh --once

head:
	go build -tags vivahead,dev -o /tmp/ardea-head ./cmd/ardea-desktop

cli:
	CGO_ENABLED=0 go build -o bin/ardea ./cmd/ardea

check:
	@unformatted="$$(gofmt -l cmd internal ui assets)"; \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt needed:"; echo "$$unformatted"; exit 1; \
	fi
	go vet ./...
	go vet -tags dev ./...
	go test ./... -count=1
	go test -tags dev ./internal/buildinfo -count=1
	bash -n tools/dev.sh tools/dev_launch.sh scripts/install_dev_app.sh
	CGO_ENABLED=0 go build -o /tmp/ardea-cli-check ./cmd/ardea && rm -f /tmp/ardea-cli-check

check-cross:
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -ldflags "-H=windowsgui" -o /tmp/ardea-desktop-win-check.exe ./cmd/ardea-desktop && rm -f /tmp/ardea-desktop-win-check.exe
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o /tmp/ardea-cli-linux-check ./cmd/ardea && rm -f /tmp/ardea-cli-linux-check

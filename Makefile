.PHONY: openapi sqlc lint test build

sqlc:
	sqlc generate

openapi:
	go run ./cmd/server --export-openapi api/openapi.json
	pnpm --dir web run codegen

lint:
	@unformatted=$$(find . -path ./vendor -prune -o -name '*.go' -print | xargs -r gofmt -l); \
	if [ -n "$$unformatted" ]; then echo "Files not formatted with gofmt:"; echo "$$unformatted"; exit 1; fi
	go vet ./...
	pnpm --dir web run typecheck
	python3 scripts/check_specs.py

test:
	go test -race -count=1 ./...

build:
	pnpm --dir web run build
	go build -o bin/splitledger ./cmd/server

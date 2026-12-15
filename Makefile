.PHONY: up down db-tools sqlc-gen sqlc-check test vet fmt lint ci run tidy

up:
	docker compose up -d

down:
	docker compose down

db-tools:
	docker compose --profile tools up -d

sqlc-gen:
	sqlc generate

sqlc-check:
	sqlc vet
	sqlc diff

test:
	go test -race -v ./...

vet:
	go vet ./...

fmt:
	gofmt -s -w .

lint:
	golangci-lint run ./...

ci: vet lint sqlc-check test

tidy:
	go mod tidy

run:
	go run ./cmd/api

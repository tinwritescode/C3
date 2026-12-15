.PHONY: up down db-tools test vet fmt lint run tidy

up:
	docker compose up -d

down:
	docker compose down

db-tools:
	docker compose --profile tools up -d

test:
	go test -race -v ./...

vet:
	go vet ./...

fmt:
	gofmt -s -w .

lint:
	golangci-lint run ./...

tidy:
	go mod tidy

run:
	go run ./cmd/api

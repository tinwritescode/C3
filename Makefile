.PHONY: test vet fmt lint run tidy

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

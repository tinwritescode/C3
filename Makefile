.PHONY: test vet fmt lint run-example

test:
	go test -race -v ./...

vet:
	go vet ./...

fmt:
	gofmt -s -w .

lint:
	golangci-lint run ./...

run-example:
	go run ./examples/notes-api/cmd/server

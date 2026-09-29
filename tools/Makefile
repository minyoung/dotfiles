BIN_DIR := bin

build: codesearch count-commands txc

codesearch:
	go build -o $(BIN_DIR)/codesearch ./cmd/codesearch

count-commands:
	go build -o $(BIN_DIR)/count-commands ./cmd/count-commands
	go build -o $(BIN_DIR)/top-commands ./cmd/top-commands

txc:
	go build -o $(BIN_DIR)/txc ./cmd/txc

test:
	go test ./...

fmt:
	gofmt -w .

lint:
	golangci-lint run ./...

vet:
	go vet ./...

check: fmt vet test

clean:
	rm -rf $(BIN_DIR)

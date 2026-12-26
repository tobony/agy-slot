GO ?= go
BIN := bin/agy-slot
DIST := dist

.PHONY: build test race vet cross clean

build:
	$(GO) build -o $(BIN) ./

test:
	$(GO) test ./...

race:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

cross:
	mkdir -p $(DIST)
	GOOS=darwin GOARCH=arm64 $(GO) build -o $(DIST)/agy-slot-darwin-arm64 ./
	GOOS=linux GOARCH=amd64 $(GO) build -o $(DIST)/agy-slot-linux-amd64 ./
	GOOS=linux GOARCH=arm64 $(GO) build -o $(DIST)/agy-slot-linux-arm64 ./
	GOOS=windows GOARCH=amd64 $(GO) build -o $(DIST)/agy-slot-windows-amd64.exe ./

clean:
	rm -rf $(BIN) $(DIST)

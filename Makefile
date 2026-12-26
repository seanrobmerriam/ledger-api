.PHONY: test run vet fmt

test:
	go test -race -count=1 ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

run:
	go run ./cmd/ledgerd

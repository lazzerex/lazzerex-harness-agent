.PHONY: build test race bench fmt vet check run

build:
	go build ./...

test:
	go test -count=1 ./...

race:
	go test -race -count=1 ./...

bench:
	go test -bench=. -benchmem -count=3 -run=^$$ ./...

fmt:
	@unformatted=$$(gofmt -l .); if [ -n "$$unformatted" ]; then echo "$$unformatted"; exit 1; fi

vet:
	go vet ./...

check: fmt vet build race

run:
	go run .

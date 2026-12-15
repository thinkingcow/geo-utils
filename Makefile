build:
	mkdir -p bin
	go build -ldflags="-s -w" -o ./bin/ ./cmd/...

install:
	go install ./cmd/...

clean:
	rm -rf bin


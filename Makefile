.PHONY: build test vet audit-demo dev run-server run-web web-install web-build clean

build:
	@mkdir -p bin
	go build -trimpath -ldflags="-s -w" -o bin/trimci ./cmd/trimci
	go build -trimpath -ldflags="-s -w" -o bin/trimci-server ./cmd/trimci-server

test:
	go test -race -count=1 ./...

vet:
	go vet ./...

audit-demo: build
	./bin/trimci audit-dir ./testdata/corpus/bloated-monorepo

run-server: build
	./bin/trimci-server

web-install:
	cd web && npm install

web-build:
	cd web && npm run build

run-web:
	cd web && npm run dev

dev: build
	@trap 'kill $$API_PID 2>/dev/null || true' EXIT INT TERM; \
	./bin/trimci-server & \
	API_PID=$$!; \
	cd web && npm run dev

clean:
	rm -rf bin web/.next web/.next-dev

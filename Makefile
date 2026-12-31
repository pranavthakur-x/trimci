export PATH := $(PATH):$(HOME)/go/bin
export WEB_PORT

.PHONY: build test vet verify-corpus dev setup-github setup-github-app run-server run-web web-install web-build clean

build:
	@mkdir -p bin
	go build -trimpath -ldflags="-s -w" -o bin/trimci ./cmd/trimci
	go build -trimpath -ldflags="-s -w" -o bin/trimci-server ./cmd/trimci-server

test:
	go test -race -count=1 ./...
	node --test scripts/setup-github-app.test.mjs

vet:
	go vet ./...

verify-corpus: build
	./bin/trimci field-trial verify-corpus testdata/fieldtrial

setup-github:
	node scripts/setup-github.mjs

setup-github-app:
	node scripts/setup-github-app.mjs

run-server: build
	./bin/trimci-server

web-install:
	cd web && npm install

web-build:
	cd web && npm run build

run-web:
	cd web && if [ -n "$$WEB_PORT" ]; then PORT="$$WEB_PORT" npm run dev; else npm run dev; fi

dev: build
	@trap 'kill $$API_PID 2>/dev/null || true' EXIT INT TERM; \
	./bin/trimci-server & \
	API_PID=$$!; \
	cd web && if [ -n "$$WEB_PORT" ]; then PORT="$$WEB_PORT" npm run dev; else npm run dev; fi

clean:
	rm -rf bin web/.next web/.next-dev

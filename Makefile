.PHONY: build build-wasm test race fuzz bench bench-extract doctor hub-test up down fmt vet release-check release-bump release-preflight

VERSION ?= 2.9.4
LDFLAGS := -s -w -X github.com/bartrumb/edgefetch/v2/internal/agent.Version=$(VERSION)

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o edgefetch ./cmd/edgefetch

build-wasm:
	GOOS=wasip1 GOARCH=wasm CGO_ENABLED=0 go build -buildmode=c-shared -trimpath -ldflags="-s -w" -o edgefetch-wasm.wasm ./cmd/edgefetch-wasm

fmt:
	gofmt -s -w .

vet:
	go vet ./...

test: vet
	go test -v -race -cover ./...

fuzz:
	go test -run '^FuzzRobotsParseAndMatch$$' -fuzz=FuzzRobotsParseAndMatch -fuzztime=3s ./internal/politeness
	go test -run '^FuzzParseRetryAfter$$' -fuzz=FuzzParseRetryAfter -fuzztime=3s ./internal/politeness
	go test -run '^FuzzIsPublicIP$$' -fuzz=FuzzIsPublicIP -fuzztime=3s ./internal/politeness
	go test -run '^FuzzClassify$$' -fuzz=FuzzClassify -fuzztime=3s ./internal/classify
	go test -run '^FuzzExtractHTML$$' -fuzz=FuzzExtractHTML -fuzztime=3s ./internal/extract
	go test -run '^FuzzParseLlmsTxt$$' -fuzz=FuzzParseLlmsTxt -fuzztime=3s ./internal/extract

bench:
	go test -bench=. -benchmem ./...

bench-extract:
	go test ./internal/hub -run TestPageKindsKeepTheirContent

doctor: build
	./edgefetch doctor

hub-test:
	cd hub && npm ci --no-audit --no-fund && npm run type-check && npm test && npm run deploy:dry

up:
	docker compose up --build -d

down:
	docker compose down

# Release versioning (see scripts/release-version.mjs). `release-bump` rewrites every lockstep version marker and
# drafts the CHANGELOG section; open a PR with the result, then a maintainer pushes the `v*` tag after merge.
BUMP ?= patch
release-check:
	node scripts/release-version.mjs check

release-bump:
	node scripts/release-version.mjs bump $(BUMP)

# Release-only checks plus the CI gates, on the commit you are about to tag (see scripts/release-preflight.sh).
release-preflight:
	bash scripts/release-preflight.sh

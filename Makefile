.PHONY: run build test test-ui test-integration cover lint fmt-check test-ui-ci docker docker-up

run:            ## Запуск локально (локальные репозитории включаются через ALLOW_LOCAL_REPOS=true)
	@if [ -f .env ]; then \
		while IFS='=' read -r name value; do \
			case "$$name" in GOOGLE_CLIENT_ID|GOOGLE_CLIENT_SECRET|GITHUB_CLIENT_ID|GITHUB_CLIENT_SECRET|OAUTH_BASE_URL) \
				if ! printenv "$$name" >/dev/null; then export "$$name=$$value"; fi ;; \
			esac; \
		done < .env; \
	fi; exec go run ./cmd/teampulse serve

build:          ## Сборка бинарника в bin/
	CGO_ENABLED=0 go build -trimpath -o bin/teampulse ./cmd/teampulse

test:           ## Модульные и HTTP-тесты
	go vet ./...
	go test -race ./...

test-ui:        ## jsdom, Chrome и Firefox при наличии TEAMPULSE_CHROME_BIN и TEAMPULSE_FIREFOX_BIN
	node --test internal/web/testdata/sw.test.cjs internal/web/testdata/launch.test.cjs internal/server/testdata/offline_view.cjs
	go test -tags reviewui -count=1 -run '^Test.*(UI|Browser)$$' -v ./internal/server

test-ui-ci:
	@set -e; \
	chrome=$${TEAMPULSE_CHROME_BIN-$$(node -p 'require("playwright").chromium.executablePath()')}; \
	test -x "$$chrome" || { printf 'Chrome is not executable: %s\n' "$$chrome" >&2; exit 1; }; \
	firefox=$${TEAMPULSE_FIREFOX_BIN-$$(node -p 'require("playwright").firefox.executablePath()')}; \
	test -x "$$firefox" || { printf 'Firefox is not executable: %s\n' "$$firefox" >&2; exit 1; }; \
	TEAMPULSE_CHROME_BIN="$$chrome" TEAMPULSE_FIREFOX_BIN="$$firefox" $(MAKE) test-ui

test-integration: ## Сценарий с реальным публичным репозиторием (нужен интернет)
	go test -count=1 -tags integration -run 'TestReal(Repository|T1Code)' -v ./internal/app/

cover:          ## Покрытие тестами
	go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

fmt-check:
	@files=$$(gofmt -l cmd internal) || exit 1; \
	if [ -n "$$files" ]; then printf '%s\n' "$$files" >&2; exit 1; fi

lint: fmt-check
	go vet ./...

docker:         ## Сборка Docker-образа
	docker build -t teampulse:latest .

docker-up:      ## Запуск через docker compose (нужен файл .env)
	docker compose up -d --build

.PHONY: test-load
LOAD_COMMITS ?= 10000
test-load: ## Синтетическая БД и локальные Git-репозитории
	LOAD_COMMITS=$(LOAD_COMMITS) go test -tags loadtest -count=1 -timeout=30m -run '^Test(SyntheticLoad|LoadParallelSync)$$' -v ./internal/server

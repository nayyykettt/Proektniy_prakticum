.PHONY: run build test test-ui test-integration cover lint docker docker-up

run:            ## Запуск локально (локальные репозитории включаются через ALLOW_LOCAL_REPOS=true)
	go run ./cmd/teampulse serve

build:          ## Сборка бинарника в bin/
	CGO_ENABLED=0 go build -trimpath -o bin/teampulse ./cmd/teampulse

test:           ## Модульные и HTTP-тесты
	go vet ./...
	go test -race ./...

test-ui:        ## jsdom, Chrome и Firefox при наличии TEAMPULSE_CHROME_BIN и TEAMPULSE_FIREFOX_BIN
	node --test internal/web/testdata/sw.test.cjs internal/web/testdata/launch.test.cjs internal/server/testdata/offline_view.cjs
	go test -tags reviewui -count=1 -run '^Test.*(UI|Browser)$$' -v ./internal/server

test-integration: ## Сценарий с реальным публичным репозиторием (нужен интернет)
	go test -tags integration -run 'TestReal(Repository|T1Code)' -v ./internal/app/

cover:          ## Покрытие тестами
	go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

lint:
	@files=$$(gofmt -l .) || exit 1; \
	if [ -n "$$files" ]; then printf '%s\n' "$$files" >&2; exit 1; fi
	go vet ./...

docker:         ## Сборка Docker-образа
	docker build -t teampulse:latest .

docker-up:      ## Запуск через docker compose (нужен файл .env)
	docker compose up -d --build

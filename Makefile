IMAGE ?= athena:local
SMOKE_PORT ?= 8080
KB_LANG ?= go

.PHONY: check vet test templ build kb-sync docker-build docker-up docker-down docker-smoke

check:
	./scripts/check.sh all

vet:
	./scripts/check.sh vet

test:
	./scripts/check.sh test

templ:
	./scripts/check.sh templ

build:
	./scripts/check.sh build

kb-sync:
	docker compose exec -T athena /app/kb-sync -lang $(KB_LANG)

docker-build:
	docker build -t $(IMAGE) .

docker-up:
	docker compose up --build -d

docker-down:
	docker compose down

docker-smoke: docker-build
	@set -eu; \
	cid=$$(docker run -d --rm -p $(SMOKE_PORT):8080 $(IMAGE)); \
	trap 'docker rm -f "$$cid" >/dev/null 2>&1 || true' EXIT; \
	for i in $$(seq 1 20); do \
		if curl -fsS "http://localhost:$(SMOKE_PORT)/healthz" >/dev/null 2>&1; then \
			echo "Athena smoke check passed on http://localhost:$(SMOKE_PORT)/healthz"; \
			exit 0; \
		fi; \
		sleep 0.5; \
	done; \
	echo "Athena smoke check failed: /healthz did not become healthy" >&2; \
	docker logs "$$cid" >&2 || true; \
	exit 1

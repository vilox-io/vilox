.PHONY: generate check engine worker desktop test verify clean
generate:
	python3 scripts/sync-branding.py
	python3 device/ios/generate-project.py
	python3 contracts/generate.py
check:
	python3 scripts/sync-branding.py --check
	python3 contracts/generate.py --check
	cd engine && go vet ./... && go test -race ./...
	cd worker && npm run check && npm test
	cd desktop && npm run check && npm test
engine:
	mkdir -p dist
	cd engine && go build -trimpath -o ../dist/vilox-engine ./cmd/vilox-engine && go build -trimpath -o ../dist/vilox ./cmd/vilox && go build -trimpath -o ../dist/vilox-ui-bridge ./cmd/vilox-ui-bridge
	cd engine && if [ "$$(go env GOOS)" = darwin ]; then go build -trimpath -o ../dist/vilox-ios-webinspector ./cmd/vilox-ios-webinspector; fi
worker:
	cd worker && npm ci && npm run build
desktop:
	cd desktop && npm ci && npm run build
test: check
	python3 scripts/smoke.py
verify:
	python3 scripts/verify-local.py
clean:
	python3 scripts/clean.py

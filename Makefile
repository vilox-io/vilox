.PHONY: generate check engine worker desktop verify clean
generate:
	python3 scripts/sync-branding.py
	python3 device/ios/generate-project.py
	python3 contracts/generate.py
check:
	python3 scripts/sync-branding.py --check
	python3 contracts/generate.py --check
	cd engine && go vet ./...
	cd worker && npm run check
	cd desktop && npm run check
engine:
	mkdir -p dist
	cd engine && go build -trimpath -o ../dist/vilox-engine ./cmd/vilox-engine && go build -trimpath -o ../dist/vilox ./cmd/vilox
	cd engine && if [ "$$(go env GOOS)" = darwin ]; then go build -trimpath -o ../dist/vilox-ios-webinspector ./cmd/vilox-ios-webinspector; fi
worker:
	cd worker && npm ci && npm run build
desktop:
	cd desktop && npm ci && npm run build
verify:
	python3 scripts/verify-local.py
clean:
	python3 scripts/clean.py

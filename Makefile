.PHONY: generate check regression engine worker studio verify clean
generate:
	python3 scripts/sync-branding.py
	python3 contracts/generate.py
check: regression
	python3 scripts/sync-branding.py --check
	python3 contracts/generate.py --check
	cd engine && go vet ./...
	cd worker && npm run check
	cd studio && npm run check
regression:
	cd worker && npm run -s build
	cd worker && node --test test/*.test.mjs test/*.test.ts
	cd engine && GOWORK=off go test -count=1 -p=2 ./...
	cd studio && node --test tests/*.test.mjs
engine:
	mkdir -p dist
	cd engine && go build -trimpath -o ../dist/vilox-engine ./cmd/vilox-engine && go build -trimpath -o ../dist/vilox ./cmd/vilox
	cd engine && if [ "$$(go env GOOS)" = darwin ]; then \
        go build -trimpath -o ../dist/vilox-ios-webinspector ./cmd/vilox-ios-webinspector && \
        device=$$(go list -m -f '{{.Dir}}' github.com/vilox-io/vilox-device) && \
        if [ -f "$$device/cmd/vilox-ios-preview/main.go" ]; then \
            go build -trimpath -ldflags "-extldflags '\"-Wl,-sectcreate,__TEXT,__info_plist,$$device/cmd/vilox-ios-preview/Info.plist\"'" -o ../dist/vilox-ios-preview github.com/vilox-io/vilox-device/cmd/vilox-ios-preview; \
        fi; \
    fi
worker:
	cd worker && npm ci && npm run build
studio:
	cd studio && npm ci && npm run build
verify:
	python3 scripts/verify-local.py
clean:
	python3 scripts/clean.py

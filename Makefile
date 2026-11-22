.PHONY: web engine test run backup

web:
	cd web && npm install && npm run build

engine:
	cd engine && npm install && npm run build && node scripts/make-goldens.mjs && node scripts/make-solar-goldens.mjs
	cp engine/dist/chart-engine.js internal/engine/chart-engine.js

test:
	go test ./...

run: web
	go run ./cmd/xingxu

backup:
	go run ./cmd/xingxu backup --data $${XINGXU_DATA_DIR:-data} --out $${XINGXU_DATA_DIR:-data}/backups/manual

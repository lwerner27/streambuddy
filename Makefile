.PHONY: test build-frontend build-server build-server-linux build-server-linux-arm64 build-server-win build-client-win dev-server clean

BIN_DIR := bin

test:
	cd server && go test -v -race ./...
	cd client/frontend && npm run build

build-frontend:
	cd client/frontend && npm run build

build-server:
	mkdir -p $(BIN_DIR)
	cd server && go build -trimpath -ldflags="-s -w" -o ../$(BIN_DIR)/streambuddy-server .

build-server-linux:
	mkdir -p $(BIN_DIR)
	cd server && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o ../$(BIN_DIR)/streambuddy-server-linux-amd64 .

build-server-linux-arm64:
	mkdir -p $(BIN_DIR)
	cd server && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o ../$(BIN_DIR)/streambuddy-server-linux-arm64 .

build-server-win:
	mkdir -p $(BIN_DIR)
	cd server && CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o ../$(BIN_DIR)/streambuddy-server.exe .

build-client-win: build-frontend
	mkdir -p $(BIN_DIR)
	cd client && CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -tags desktop,production -trimpath -ldflags="-H windowsgui -s -w" -o ../$(BIN_DIR)/StreamBuddy.exe .

dev-server: build-frontend
	cd server && go run . --dev --addr :8080 --password friends --web-dir ../client/frontend/dist

clean:
	rm -rf $(BIN_DIR) client/frontend/dist

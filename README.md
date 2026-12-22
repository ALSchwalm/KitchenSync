# KitchenSync

A simple, transparent, hub-and-spoke file synchronization server and Android client.

## Features
- **Hub-and-spoke sync** with deterministic 3-way reconciliation (`Base` vs `Local` vs `Remote`) and monotonic per-folder sequence numbers.
- **Folder modes**: `Send & Receive`, `Server → Device` (receive-only), and `Device → Server` (send-only), enforced on both client and server.
- **First-class observability**: Live active transfers with speed/progress, per-folder sync state, inline sync issues, and activity logs.
- **Secure pairing & auth**: Single-use QR-code pairing tokens (`kitchensync://pair?...`) and 256-bit per-device bearer tokens (stored hashed on server, encrypted on Android) with instant revocation.
- **Sandboxed Android storage**: Uses Android's Storage Access Framework (`ACTION_OPEN_DOCUMENT_TREE`) so the app only accesses folders you explicitly grant.

## Running the Server (Docker / GHCR)

Pushing to `main`/`master` builds and publishes `ghcr.io/<owner>/<repo>:latest` (amd64 + arm64) via GitHub Actions.

```bash
docker run -d \
  --name kitchensync \
  -p 8384:8384 \
  -e KITCHENSYNC_PUBLIC_URL=https://sync.example.com \
  -v /path/to/data:/data \
  -v /path/to/sync:/sync \
  ghcr.io/<owner>/<repo>:latest
```

## Local Development

```bash
# Build Web UI + Go server & CLI client
(cd web && npm install && npm run build)
go build -o kitchensync-server ./cmd/server
go build -o kitchensync-client ./cmd/client

# Run tests
go test -v -race ./...
```

## Android App

Open `android/` in Android Studio (JDK 17/21), or build with Gradle (`./gradlew assembleDebug` / `gradle:8.11.1-jdk17` container).

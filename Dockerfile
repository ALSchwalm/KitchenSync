# Stage 1: Build React Web UI
FROM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json* ./
RUN npm ci || npm install
COPY web/ ./
RUN npm run build

# Stage 2: Build Go server binary (with embedded Web UI)
FROM golang:1.26-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY --from=web-builder /src/internal/webapi/dist ./internal/webapi/dist
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/kitchensync-server ./cmd/server

# Stage 3: Minimal runtime image
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=go-builder /out/kitchensync-server /usr/local/bin/kitchensync-server
ENV KITCHENSYNC_LISTEN=:8384
ENV KITCHENSYNC_DATA_DIR=/data
VOLUME ["/data", "/sync"]
EXPOSE 8384
ENTRYPOINT ["kitchensync-server"]

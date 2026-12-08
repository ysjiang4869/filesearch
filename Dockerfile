# Stage 1: Build Vue 3 SPA
FROM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json* ./
RUN npm ci || npm install
COPY web/ ./
RUN npm run build

# Stage 2: Build Go single binary with embedded SPA
FROM golang:1.24-bookworm AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY --from=web-builder /src/internal/webembed/dist ./internal/webembed/dist
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/filesearch ./cmd/filesearch

# Stage 3: Minimal runtime with on-demand document & OCR CLI tools (zero background daemons)
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    tzdata \
    poppler-utils \
    catdoc \
    tesseract-ocr \
    tesseract-ocr-chi-sim \
    tesseract-ocr-eng \
    && rm -rf /var/lib/apt/lists/*

ENV TZ=Asia/Shanghai \
    FILESEARCH_ADDR=:8080 \
    FILESEARCH_DATA_DIR=/data \
    FILESEARCH_NAS_ROOT=/nas \
    FILESEARCH_TESSERACT_LANG=chi_sim+eng

WORKDIR /app
COPY --from=go-builder /out/filesearch /usr/local/bin/filesearch

EXPOSE 8080
VOLUME ["/data"]
ENTRYPOINT ["/usr/local/bin/filesearch"]

# Production image for AXERP.
#
# Three stages because the app has three build inputs: the templ views (Go source,
# generated files are committed), the frontend bundle (Vite), and the Go binary itself.
# The runtime stage carries Chromium, because payslip PDFs are rendered by a headless
# browser (internal/platform/pdf).

# ---------------------------------------------------------------- frontend
FROM node:22-slim AS assets
WORKDIR /src
COPY package.json package-lock.json ./
RUN npm ci
COPY vite.config.ts ./
COPY web ./web
RUN npm run build

# ---------------------------------------------------------------- backend
FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Assets are produced by the stage above, not by the Go build.
COPY --from=assets /src/web/dist ./web/dist
# All three commands ship in the image: the server, the migration runner and the seeder.
# Migrations must be runnable inside the container, otherwise a Compose install would have to
# expose Postgres to the host just to create its own schema.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
      -o /out/axerp ./cmd/server \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
      -o /out/axerp-migrate ./cmd/migrate \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
      -o /out/axerp-seed ./cmd/seed

# ---------------------------------------------------------------- runtime
FROM debian:bookworm-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      chromium ca-certificates tzdata postgresql-client curl \
 && rm -rf /var/lib/apt/lists/*
# The PDF renderer looks for a chrome/chromium binary on PATH.
ENV CHROME_PATH=/usr/bin/chromium

WORKDIR /app
COPY --from=build /out/axerp /out/axerp-migrate /out/axerp-seed /app/
# web/dist is read from disk relative to the working directory.
COPY --from=build /src/web/dist /app/web/dist
RUN mkdir -p /app/storage/uploads /app/backups \
 && useradd --system --uid 10001 --home /app axerp \
 && chown -R axerp:axerp /app
USER axerp

ENV APP_ENV=production PORT=8080 STORAGE_ROOT=/app/storage/uploads
EXPOSE 8080
# The binary takes no flags; health is the HTTP endpoint it already serves.
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s \
  CMD curl -fsS http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["/app/axerp"]

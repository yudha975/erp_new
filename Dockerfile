# Production image for AXERP.
#
# It runs alone (PostgreSQL included, all data in /data) or, when DATABASE_URL is set, with
# a database that runs elsewhere. deploy/entrypoint.sh decides.
#
# Three stages because the app has three build inputs: the templ views (turned into Go
# here), the frontend bundle (Vite), and the Go binary itself.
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
# The same version of templ as the library in go.mod, because the two belong together.
RUN go install github.com/a-h/templ/cmd/templ@"$(go list -m -f '{{.Version}}' github.com/a-h/templ)"
COPY . .
RUN templ generate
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
# PostgreSQL 16 comes from its own packages: Debian 12 has 15, whose pg_dump refuses to back
# up the 16 that Compose uses. No cluster is made here, that happens in /data.
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      chromium ca-certificates tzdata curl postgresql-common \
 && sed -i 's/^#\?create_main_cluster.*/create_main_cluster = false/' /etc/postgresql-common/createcluster.conf \
 && /usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y \
 && apt-get install -y --no-install-recommends postgresql-16 \
 && rm -rf /var/lib/apt/lists/*
# The PDF renderer looks for a chrome/chromium binary on PATH.
ENV CHROME_PATH=/usr/bin/chromium

WORKDIR /app
COPY --from=build /out/axerp /out/axerp-migrate /out/axerp-seed /app/
# web/dist is read from disk relative to the working directory.
COPY --from=build /src/web/dist /app/web/dist
COPY scripts /app/scripts
COPY deploy/entrypoint.sh /app/entrypoint.sh
# A new volume takes over the owner of /data, so nothing here has to run as root.
RUN mkdir -p /app/storage/uploads /app/backups /data \
 && useradd --system --uid 10001 --home /app axerp \
 && chown -R axerp:axerp /app /data
USER axerp

ENV APP_ENV=production PORT=8080 STORAGE_ROOT=/app/storage/uploads
EXPOSE 8080
# The binary takes no flags; health is the HTTP endpoint it already serves.
HEALTHCHECK --interval=30s --timeout=3s --start-period=60s \
  CMD curl -fsS "http://127.0.0.1:${PORT}/healthz" || exit 1
ENTRYPOINT ["/app/entrypoint.sh"]

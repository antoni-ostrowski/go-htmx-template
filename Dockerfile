# Build: debian trixie + mise toolchain (Go, templ, tailwind).
# Runtime: trixie-slim + single binary. All installs use cache mounts,
# source is copied last so tool + dep layers stay cached.
FROM debian:trixie AS base
ENV DEBIAN_FRONTEND=noninteractive \
    MISE_DATA_DIR=/mise \
    MISE_TRUST_ALL_CONFIG=1 \
    GOMODCACHE=/go/pkg/mod \
    GOCACHE=/root/.cache/go-build \
    PATH=/mise/shims:/root/.local/bin:$PATH
RUN --mount=type=cache,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,target=/var/lib/apt/lists,sharing=locked \
    apt-get update && apt-get install -y --no-install-recommends ca-certificates curl git
RUN --mount=type=cache,target=/root/.cache/mise,sharing=locked \
    curl -fsSL https://mise.jdx.dev/install.sh | sh

# Toolchain layer: busts only when mise.toml changes.
FROM base AS tools
WORKDIR /app
COPY --link mise.toml ./
RUN --mount=type=cache,target=/root/.cache/mise,sharing=locked \
    --mount=type=cache,target=/mise/cache,sharing=locked \
    mise install

# Deps layer: busts only when go.mod/go.sum change.
FROM tools AS deps
COPY --link go.mod go.sum ./
RUN --mount=type=cache,target=/root/.cache/mise,sharing=locked \
    --mount=type=cache,target=/go/pkg/mod,sharing=locked \
    --mount=type=cache,target=/root/.cache/go-build,sharing=locked \
    mise exec -- go mod download

# App build: templ generate + minified CSS + binary via mise task.
FROM deps AS build
ENV CGO_ENABLED=0
COPY --link . ./
RUN --mount=type=cache,target=/root/.cache/mise,sharing=locked \
    --mount=type=cache,target=/go/pkg/mod,sharing=locked \
    --mount=type=cache,target=/root/.cache/go-build,sharing=locked \
    mise run build

# Prod: slim + binary only. Data lives in /pb_data (mount a volume).
FROM debian:trixie-slim AS prod
ENV DEBIAN_FRONTEND=noninteractive \
    APP_ENV=production
RUN --mount=type=cache,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,target=/var/lib/apt/lists,sharing=locked \
    apt-get update && apt-get install -y --no-install-recommends ca-certificates
COPY --from=build /app/tmp/app /usr/local/bin/app
EXPOSE 8080
CMD ["app", "serve", "--http=:8080", "--dir=/pb_data"]

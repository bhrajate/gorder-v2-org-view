# syntax=docker/dockerfile:1.7

# ---- build stage ------------------------------------------------------
# Build context is the repo root so the "replace" directive in each
# service's go.mod can see ../common. We cache the module download
# explicitly because go.sum changes rarely and module fetches dominate
# build time otherwise.
FROM golang:1.23-alpine AS builder
WORKDIR /src

# Copy common first (used by all services) and the target service's
# module files so "go mod download" has what it needs.
COPY internal/common ./internal/common
COPY internal/order ./internal/order

WORKDIR /src/internal/order
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    go mod download

RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 GOOS=linux \
    go build -trimpath -ldflags="-s -w" -o /out/order .

# ---- runtime stage ----------------------------------------------------
# distroless/static gives us a tiny image with a non-root user and no
# shell to escalate through. The service owns its config mount.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/order /order
COPY internal/common/config/global.yaml /etc/gorder/global.yaml

# The default entrypoint reads config from the working directory's
# relative path (../../common/config) — easier to use the mounted
# /etc/gorder path by setting the standard viper env override.
ENV VIPER_CONFIG_PATH=/etc/gorder
USER nonroot:nonroot
EXPOSE 8282 5002
ENTRYPOINT ["/order"]

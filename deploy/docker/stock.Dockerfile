# syntax=docker/dockerfile:1.7
FROM golang:1.23-alpine AS builder
WORKDIR /src

COPY internal/common ./internal/common
COPY internal/stock ./internal/stock

WORKDIR /src/internal/stock
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    go mod download

RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 GOOS=linux \
    go build -trimpath -ldflags="-s -w" -o /out/stock .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/stock /stock
COPY internal/common/config/global.yaml /etc/gorder/global.yaml
ENV VIPER_CONFIG_PATH=/etc/gorder
USER nonroot:nonroot
EXPOSE 5003 8286
ENTRYPOINT ["/stock"]

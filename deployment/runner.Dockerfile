FROM --platform=$BUILDPLATFORM golang:1.26.10-bookworm AS build
WORKDIR /src
ENV GOTOOLCHAIN=local
COPY go.mod go.sum ./
COPY vendor ./vendor
COPY internal/pluginrunner ./internal/pluginrunner
COPY cmd/plugin-runner ./cmd/plugin-runner
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -mod=vendor -trimpath -ldflags="-s -w" -o /out/plugin-runner ./cmd/plugin-runner

FROM alpine:3.23
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -g 10001 runner \
    && adduser -D -u 10001 -G runner runner \
    && mkdir -p /data/plugins \
    && chown -R 10001:10001 /data/plugins
COPY --from=build /out/plugin-runner /plugin-runner
USER 10001:10001
EXPOSE 8099
ENTRYPOINT ["/plugin-runner"]

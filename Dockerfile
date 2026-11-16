FROM --platform=$BUILDPLATFORM golang:1.26.10-bookworm AS build
WORKDIR /src
ENV GOTOOLCHAIN=local
COPY . .
ARG TARGETOS
ARG TARGETARCH
RUN if [ -f vendor/modules.txt ]; then mode=vendor; else mode=readonly; fi; \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -mod=$mode -trimpath -o /out/bot ./cmd/bot

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/bot /bot
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/bot"]
CMD ["serve"]

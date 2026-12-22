# syntax=docker/dockerfile:1.7
FROM --platform=$BUILDPLATFORM golang:1.27.5-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=0.1.0-dev
ARG COMMIT=dev
ARG BUILD_DATE=unknown
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${BUILD_DATE}" \
    -o /out/boond ./cmd/boond && \
    mkdir -p /out/data

# Alpine is used instead of a distroless base so the admin console can run
# pg_dump for on-demand database archives.
FROM alpine:3.25
RUN apk add --no-cache ca-certificates postgresql-client \
    && addgroup -g 65532 -S nonroot \
    && adduser -u 65532 -S -G nonroot -h /data nonroot
COPY --from=build /out/boond /usr/local/bin/boond
COPY --from=build --chown=nonroot:nonroot /out/data /data
USER nonroot:nonroot
WORKDIR /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
    CMD ["/usr/local/bin/boond", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/boond"]
CMD ["serve"]

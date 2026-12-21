# syntax=docker/dockerfile:1
ARG BUILDER_IMAGE=golang:1.25-alpine
ARG RUNTIME_IMAGE=alpine:3.23

FROM ${BUILDER_IMAGE} AS builder
# The pinned go-ethereum signing implementation requires CGO.
RUN apk add --no-cache build-base
WORKDIR /src
COPY go.mod go.sum ./
COPY third_party/xlayer-sdk/pqc/go/go.mod third_party/xlayer-sdk/pqc/go/go.sum ./third_party/xlayer-sdk/pqc/go/
RUN go mod download

COPY main.go ./
COPY bench/ ./bench/
COPY utils/ ./utils/
COPY third_party/xlayer-sdk/pqc/go/ ./third_party/xlayer-sdk/pqc/go/
RUN CGO_ENABLED=1 \
    go build -mod=readonly -trimpath -ldflags="-s -w" -o /out/adventure .

FROM ${RUNTIME_IMAGE}
RUN apk add --no-cache ca-certificates openssl \
    && addgroup -g 10001 adventure \
    && adduser -D -H -u 10001 -G adventure adventure \
    && mkdir -p /app/testdata/artifacts \
    && chown adventure:adventure /app/testdata/artifacts
WORKDIR /app
COPY --from=builder /out/adventure /usr/local/bin/adventure
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/adventure"]
CMD ["--help"]

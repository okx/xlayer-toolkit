# syntax=docker/dockerfile:1
ARG RUNTIME_IMAGE=alpine:3.23

FROM ${RUNTIME_IMAGE}
RUN apk add --no-cache ca-certificates openssl \
    && addgroup -g 10001 adventure \
    && adduser -D -H -u 10001 -G adventure adventure \
    && mkdir -p /app/testdata/artifacts \
    && chown adventure:adventure /app/testdata/artifacts
WORKDIR /app
COPY dist/adventure /usr/local/bin/adventure
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/adventure"]
CMD ["--help"]

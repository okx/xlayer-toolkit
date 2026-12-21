# syntax=docker/dockerfile:1
ARG BUILDER_IMAGE=golang:1.25-alpine

FROM ${BUILDER_IMAGE} AS builder
# The pinned go-ethereum signing implementation requires CGO.
RUN apk add --no-cache bash build-base
WORKDIR /src
COPY go.mod go.sum ./
COPY third_party/xlayer-sdk/pqc/go/go.mod third_party/xlayer-sdk/pqc/go/go.sum ./third_party/xlayer-sdk/pqc/go/
RUN go mod download

COPY main.go ./
COPY bench/ ./bench/
COPY utils/ ./utils/
COPY third_party/xlayer-sdk/pqc/go/ ./third_party/xlayer-sdk/pqc/go/
COPY .okone-cicd/compile/build.sh .okone-cicd/compile/build.sh
RUN bash .okone-cicd/compile/build.sh

FROM scratch
COPY --from=builder /src/dist/adventure /adventure

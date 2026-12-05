# Shapin example — Dockerfile.

# The default of an ARG used as the image tag is pinned
ARG GO_VERSION=1.22.1
FROM golang:${GO_VERSION} AS build
RUN go version

# Flags and the AS alias are kept
FROM --platform=$BUILDPLATFORM node:20.11.0-alpine AS web
RUN node --version

# Already pinned: --update moves it, keeping the -alpine variant
# golang:1.22.1-alpine
FROM golang@sha256:0466223b8544fb7d4ff04748acc4d75a608234bf4e79563bff208d2060c0dd79 AS tools

# alpine:3.18
FROM alpine@sha256:de0eb0b3f2a47ba1eb89389859a9bd88b28e82f5826b6969ad604979713c2d4f
COPY --from=build /go /go

# Left as is
FROM scratch AS export

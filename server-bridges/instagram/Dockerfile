# mautrix-instagram, from mautrix/meta at the release below, plus our patch, pins-and-view-once.patch with pins.go
# (../README.md), built as upstream's own Dockerfile.ig and build-ig.sh do.
FROM golang:1-alpine3.24@sha256:73ccbb50bd7aee45389a12248d61e76f144a841429551fd6208201b535b09868 AS source

ARG VERSION=v0.2611.0
ARG COMMIT=16f0987cee69791c0da6ccb4387b34a1a954a540
# Go compiles this many packages at once, for a small server.
ENV GOFLAGS=-p=2

RUN apk add --no-cache git ca-certificates build-base su-exec olm-dev

WORKDIR /build
# The tag comes along because maubuild writes it into the version the bridge reports.
RUN git init -q . \
  && git fetch -q --depth 1 https://github.com/mautrix/meta.git "refs/tags/$VERSION:refs/tags/$VERSION" \
  && test "$(git rev-parse "$VERSION^{commit}")" = "$COMMIT" \
  && git checkout -q "$COMMIT"
COPY pins-and-view-once.patch /tmp/
RUN git apply --verbose /tmp/pins-and-view-once.patch
COPY pins.go pins_test.go pkg/igconnector/
COPY viewonce_test.go pkg/msgconv/igconv/

# /build now holds the whole changed source, which ../release.sh publishes as it is.
FROM source AS builder
RUN go test -count=1 -v -run '^(TestPinLines|TestWritePin|TestParsePinRequest|TestPinFeatures|TestViewLimited)$' ./pkg/igconnector/ ./pkg/msgconv/igconv/
RUN ./build-ig.sh

FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf

ENV UID=1337 \
    GID=1337

RUN apk add --no-cache ffmpeg su-exec ca-certificates olm bash jq yq-go curl

# Under the name upstream's published ig- image gives it, so either image starts the same way.
COPY --from=builder /build/mautrix-instagram /usr/bin/mautrix-meta
COPY --from=builder /build/docker-run.sh /docker-run.sh
VOLUME /data

CMD ["/docker-run.sh"]

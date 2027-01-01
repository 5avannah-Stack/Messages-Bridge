# mautrix-whatsapp at the release below plus our three patches, redundant-media-copies.patch, pins.patch with pins.go and
# view-once.patch (../README.md), built as upstream's own Dockerfile and build.sh do.
FROM golang:1-alpine3.24@sha256:73ccbb50bd7aee45389a12248d61e76f144a841429551fd6208201b535b09868 AS source

ARG VERSION=v0.2612.0
ARG COMMIT=5175488d970d5dd3805586bf26079f1ac0a263f1
# Go compiles this many packages at once, for a small server.
ENV GOFLAGS=-p=2

RUN apk add --no-cache git ca-certificates build-base su-exec olm-dev

WORKDIR /build
# The tag comes along because maubuild writes it into the version the bridge reports.
RUN git init -q . \
  && git fetch -q --depth 1 https://github.com/mautrix/whatsapp.git "refs/tags/$VERSION:refs/tags/$VERSION" \
  && test "$(git rev-parse "$VERSION^{commit}")" = "$COMMIT" \
  && git checkout -q "$COMMIT"
COPY redundant-media-copies.patch pins.patch view-once.patch /tmp/
RUN git apply --verbose /tmp/redundant-media-copies.patch /tmp/pins.patch /tmp/view-once.patch
COPY mediacopy_test.go pins.go pins_test.go viewonce_test.go pkg/connector/

# /build now holds the whole changed source, which ../release.sh publishes as it is.
FROM source AS builder
RUN go test -count=1 -v -run '^(TestIsRedundantMediaCopy|TestPins|TestParsePinRequest|TestViewOnce)$' ./pkg/connector/
RUN ./build.sh

FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf

ENV UID=1337 \
    GID=1337

RUN apk add --no-cache ffmpeg su-exec ca-certificates olm bash jq curl yq-go lottieconverter

COPY --from=builder /build/mautrix-whatsapp /usr/bin/mautrix-whatsapp
COPY --from=builder /build/docker-run.sh /docker-run.sh
VOLUME /data

CMD ["/docker-run.sh"]

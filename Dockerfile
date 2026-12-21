# Watchtower ships in this image as a second entrypoint: the operator synthesizes
# an Application that runs the same image with `command: ["/watchtower"]`, and
# finds this image by name through OPERATOR_IMAGE. Its binary embeds a Next.js
# static export, so it cannot be rebuilt from Go source here.

ARG DOCKER_HUB=docker.io
FROM --platform=$BUILDPLATFORM ${DOCKER_HUB}/golang:1.27.5 AS build-base

FROM build-base AS watchtower
ARG TARGETARCH
ARG WATCHTOWER_VERSION=v0.15.5
WORKDIR /release
RUN set -eu; \
    files="https://artifactregistry.googleapis.com/download/v1/projects/wandb-production/locations/us/repositories/watchtower-releases/files"; \
    asset="watchtower-linux-${TARGETARCH}.tar.gz"; \
    for name in "$asset" watchtower-linux-checksums.txt; do \
        curl -fsSL --retry 3 -o "$name" "$files/watchtower:$WATCHTOWER_VERSION:$name:download?alt=media"; \
    done; \
    awk -v asset="$asset" '$2 == asset' watchtower-linux-checksums.txt | sha256sum -c -; \
    tar -xzf "$asset"; \
    chmod 0755 watchtower

FROM build-base AS manager-builder

ARG TARGETOS
ARG TARGETARCH

WORKDIR /workspace
# Copy the Go Modules manifests
COPY go.mod go.mod
COPY go.sum go.sum
# cache deps before building and copying source so that we don't need to re-download as much
# and so that source changes don't invalidate our downloaded layer
RUN go mod download

# Copy the go source
COPY cmd/ cmd/
COPY api/ api/
COPY pkg/ pkg/
COPY internal/ internal/

# Build
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -a -o manager ./cmd/manager
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -a -o crd-installer ./cmd/crd-installer

FROM registry.access.redhat.com/ubi9/ubi-minimal

WORKDIR /
COPY --from=manager-builder /workspace/manager .
COPY --from=manager-builder /workspace/crd-installer .
# Released CGO-free and statically linked, so it runs unmodified on this glibc base.
COPY --from=watchtower /release/watchtower /watchtower
# Produced by `make download-grafana-plugins`; Grafana's init container copies these out.
COPY grafana-plugins /opt/wandb/grafana-plugins

RUN mkdir -p /helm/.cache/helm /helm/.config/helm /helm/.local/share/helm && \
    chown -R 65532:65532 /helm

USER 65532:65532

ENV HELM_CACHE_HOME=/helm/.cache/helm
ENV HELM_CONFIG_HOME=/helm/.config/helm
ENV HELM_DATA_HOME=/helm/.local/share/helm
ENV OPERATOR_MODE=production

ENTRYPOINT ["/manager"]

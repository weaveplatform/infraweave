# Generated pins: infraweave-image runner generate renders them from versions.json.
# /bin/tofu can be replaced by the launcher's read-only per-run tool mount.
FROM alpine:3.25.0@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
ARG TARGETARCH
LABEL org.opencontainers.image.title="infraweave-runner-opentofu" \
      org.opencontainers.image.description="infraweave runner with opentofu installed" \
      org.opencontainers.image.version="1.13.12" \
      org.opencontainers.image.source="https://github.com/weaveplatform/infraweave"
RUN apk add --no-cache bash ca-certificates curl git jq openssh-client procps tzdata \
 && addgroup -g 1983 infraweave \
 && adduser -D -u 1983 -G infraweave -s /bin/bash infraweave \
 && install -d -o 1983 -g 1983 /mnt/workspace
RUN case "$TARGETARCH" in \
      amd64) sum=8b3aaaedb04ee0744419d9af85b19f86f7c2e9573c1624bb6cadd3d7ed4634db ;; \
      arm64) sum=b7e63253f186194c3b6f3a394dc6b80ee3eda728d65014997cc38cec9d40f6cc ;; \
      *) exit 1 ;; \
    esac \
 && curl --fail --location --retry 3 "https://github.com/opentofu/opentofu/releases/download/v1.13.12/tofu_1.13.12_linux_${TARGETARCH}.zip" -o /tmp/tool.zip \
 && echo "$sum  /tmp/tool.zip" | sha256sum -c - \
 && unzip -q /tmp/tool.zip tofu -d /bin \
 && chmod 0755 /bin/tofu \
 && install -d /usr/share/licenses/opentofu \
 && unzip -p /tmp/tool.zip LICENSE > /usr/share/licenses/opentofu/LICENSE \
 && rm /tmp/tool.zip
USER 1983:1983
WORKDIR /mnt/workspace

# Generated pins: infraweave-image runner generate renders them from versions.json.
# /bin/tofu can be replaced by the launcher's read-only per-run tool mount.
FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
ARG TARGETARCH
LABEL org.opencontainers.image.title="infraweave-runner-opentofu" \
      org.opencontainers.image.description="infraweave runner with opentofu installed" \
      org.opencontainers.image.version="1.13.14" \
      org.opencontainers.image.source="https://github.com/weaveplatform/infraweave"
RUN apk add --no-cache bash ca-certificates curl git jq openssh-client procps tzdata \
 && addgroup -g 1983 infraweave \
 && adduser -D -u 1983 -G infraweave -s /bin/bash infraweave \
 && install -d -o 1983 -g 1983 /mnt/workspace
RUN case "$TARGETARCH" in \
      amd64) sum=0d0db2d476be176904cb4f3052560ee9ca2c85cf6c8d707186988ffd4ef18bea ;; \
      arm64) sum=fe9bfdd04b2dc8cd54ed840f19a8fb0fdd174f7a16f174a281c03f1bfaeb23f7 ;; \
      *) exit 1 ;; \
    esac \
 && curl --fail --location --retry 3 "https://github.com/opentofu/opentofu/releases/download/v1.13.14/tofu_1.13.14_linux_${TARGETARCH}.zip" -o /tmp/tool.zip \
 && echo "$sum  /tmp/tool.zip" | sha256sum -c - \
 && unzip -q /tmp/tool.zip tofu -d /bin \
 && chmod 0755 /bin/tofu \
 && install -d /usr/share/licenses/opentofu \
 && unzip -p /tmp/tool.zip LICENSE > /usr/share/licenses/opentofu/LICENSE \
 && rm /tmp/tool.zip
USER 1983:1983
WORKDIR /mnt/workspace

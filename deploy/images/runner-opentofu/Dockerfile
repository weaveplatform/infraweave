# Generated pins: infraweave-image runner generate renders them from versions.json.
# /bin/tofu can be replaced by the launcher's read-only per-run tool mount.
FROM alpine:3.25.0@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
ARG TARGETARCH
LABEL org.opencontainers.image.title="infraweave-runner-opentofu" \
      org.opencontainers.image.description="infraweave runner with opentofu installed" \
      org.opencontainers.image.version="1.13.13" \
      org.opencontainers.image.source="https://github.com/weaveplatform/infraweave"
RUN apk add --no-cache bash ca-certificates curl git jq openssh-client procps tzdata \
 && addgroup -g 1983 infraweave \
 && adduser -D -u 1983 -G infraweave -s /bin/bash infraweave \
 && install -d -o 1983 -g 1983 /mnt/workspace
RUN case "$TARGETARCH" in \
      amd64) sum=fd5382d25a14f19fd03c6190407bd1e940492b81cbf72c00a6d0743a0eba7068 ;; \
      arm64) sum=166c14e6ac6f13425a17f6167a2871f319ce6064c010d80b20138cc9047da235 ;; \
      *) exit 1 ;; \
    esac \
 && curl --fail --location --retry 3 "https://github.com/opentofu/opentofu/releases/download/v1.13.13/tofu_1.13.13_linux_${TARGETARCH}.zip" -o /tmp/tool.zip \
 && echo "$sum  /tmp/tool.zip" | sha256sum -c - \
 && unzip -q /tmp/tool.zip tofu -d /bin \
 && chmod 0755 /bin/tofu \
 && install -d /usr/share/licenses/opentofu \
 && unzip -p /tmp/tool.zip LICENSE > /usr/share/licenses/opentofu/LICENSE \
 && rm /tmp/tool.zip
USER 1983:1983
WORKDIR /mnt/workspace

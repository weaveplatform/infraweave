# Generated pins: infraweave-image runner generate renders them from versions.json.
# /bin/terraform can be replaced by the launcher's read-only per-run tool mount.
FROM alpine:3.25.0@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
ARG TARGETARCH
LABEL org.opencontainers.image.title="infraweave-runner-terraform" \
      org.opencontainers.image.description="infraweave runner with terraform installed" \
      org.opencontainers.image.version="1.17.3" \
      org.opencontainers.image.source="https://github.com/weaveplatform/infraweave"
RUN apk add --no-cache bash ca-certificates curl git jq openssh-client procps tzdata \
 && addgroup -g 1983 infraweave \
 && adduser -D -u 1983 -G infraweave -s /bin/bash infraweave \
 && install -d -o 1983 -g 1983 /mnt/workspace
RUN case "$TARGETARCH" in \
      amd64) sum=c020da3e2b9e6ab1484119034bfe4233aa2b1669fc10e2455edded020ccd0510 ;; \
      arm64) sum=f776c79bfd8ab9c2ddef36a2a2c27b8b44f9cd0ab56f7e6ce1e39e5884a985db ;; \
      *) exit 1 ;; \
    esac \
 && curl --fail --location --retry 3 "https://releases.hashicorp.com/terraform/1.17.3/terraform_1.17.3_linux_${TARGETARCH}.zip" -o /tmp/tool.zip \
 && echo "$sum  /tmp/tool.zip" | sha256sum -c - \
 && unzip -q /tmp/tool.zip terraform -d /bin \
 && chmod 0755 /bin/terraform \
 && install -d /usr/share/licenses/terraform \
 && unzip -p /tmp/tool.zip LICENSE.txt > /usr/share/licenses/terraform/LICENSE \
 && rm /tmp/tool.zip
USER 1983:1983
WORKDIR /mnt/workspace

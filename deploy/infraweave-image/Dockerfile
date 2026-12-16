# The infraweave image: the static infraweave binary the build context
# holds for the target architecture, built with GOFIPS140=certified, on
# distroless static, which adds the system trust roots and nothing that
# runs. deploy/docker-bake.hcl builds this image from the binaries its build
# context holds; the worker image is this recipe, and bootstrap init
# containers copy the binary from /usr/local/bin, where the Kubernetes
# executor expects it.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS base
ARG TARGETARCH
ARG RUN_AS=1983:1983
COPY --chmod=0555 infraweave-linux-${TARGETARCH} /usr/local/bin/infraweave
USER ${RUN_AS}
ENTRYPOINT ["/usr/local/bin/infraweave"]

# The -cover build's image: its binary writes covmeta and covcounters files
# to GOCOVERDIR as it exits, and /tmp is the one path a read-only root file
# system leaves writable. infraweave-coverflush moves those files out of a
# container that has no shell, so only this stage holds it.
FROM base AS cover
ARG TARGETARCH
COPY --chmod=0555 infraweave-coverflush-linux-${TARGETARCH} /usr/local/bin/infraweave-coverflush
ENV GOCOVERDIR=/tmp

# The last stage, so a build that names no stage builds the release image.
FROM base AS release

# Base images are pinned by digest because a tag can be moved; the tag stays to name the version.

# Build stage: cgo stays off so the binary is static and the run stage needs no libc.
FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
# The wildcard lets this work before the module has dependencies, and so a go.sum.
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
# The image has no git history, so the commit is passed in to name the version.
ARG VERSION
# The cache mount keeps compiled packages between builds, so a change recompiles
# only what it touched.
RUN --mount=type=cache,target=/root/.cache/go-build \
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.buildVersion=${VERSION}" -o /invend ./cmd/invend
# The run stage has no shell to create this with.
RUN mkdir /data

# Run stage: holds only the binary and its data directory.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /invend /invend
# The licence requires the text to travel with the binary.
COPY LICENSE /LICENSE
# /data must be owned by the server's user before VOLUME: a new named volume
# copies this directory's ownership, and root-owned data can't be written.
COPY --from=build --chown=nonroot:nonroot /data /data
VOLUME /data
EXPOSE 8080
# A published port arrives on an interface that isn't the container's loopback.
ENV INVEND_HOST=0.0.0.0
# On the volume, so the data outlives the container.
ENV INVEND_DB_PATH=/data/invend.db
USER nonroot:nonroot
# The image has no shell or curl, so the binary checks itself.
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --start-interval=1s --retries=3 \
	CMD ["/invend", "healthcheck"]
ENTRYPOINT ["/invend"]

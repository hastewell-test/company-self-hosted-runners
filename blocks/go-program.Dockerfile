FROM golang:1.27.3-alpine@sha256:d200d2dd76b03a99b52651fd1325aff7dcd35422c35c01bac56571b0507f3deb AS build
ARG PROGRAM
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY go-library ./go-library
COPY ${PROGRAM}/*.go ./${PROGRAM}/
RUN CGO_ENABLED=0 go build -o /program ./${PROGRAM}

FROM docker:29.10.1-dind-rootless@sha256:5e9c9ba41ba85de700f2b27e8fca05e85c05c68a5412ac7fd790b07fe039262f AS on-docker-image
ARG PROGRAM
USER root
RUN apk add --no-cache coreutils btrfs-progs
COPY --from=build /program /usr/local/bin/${PROGRAM}
HEALTHCHECK --interval=10s --retries=1 --start-period=10s --start-interval=2s \
  CMD if [ -e /run/problems ]; then cat /run/problems; exit 1; fi

FROM ghcr.io/actions/actions-runner:latest AS on-runner-image
ARG PROGRAM
COPY --from=build /program /usr/local/bin/${PROGRAM}
HEALTHCHECK --interval=10s --retries=1 --start-period=10s --start-interval=2s \
  CMD if [ -e /run/problems ]; then cat /run/problems; exit 1; fi

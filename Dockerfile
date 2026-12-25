# Build a static binary, then copy it into an image that has no shell and
# no package manager.
# Each base image has a digest. A tag can change, a digest cannot. Each
# digest is the digest of an image index with linux/amd64 and linux/arm64.
#
# The build stage operates on the platform of the builder and makes the
# binary for the platform of the image. Thus a build for a different
# platform needs no emulator.
FROM --platform=$BUILDPLATFORM golang:1.27@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
ARG VERSION=dev
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /warren ./cmd/warren

# This stage has no RUN line. Thus it also needs no emulator.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /warren /warren
USER 65532:65532
ENTRYPOINT ["/warren"]

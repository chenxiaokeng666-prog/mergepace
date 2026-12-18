# Small image for Cloud Run or any container host: `docker build -t mergepace .`
# The build stage runs on the building machine and Go cross-compiles for the
# image's machine (`--platform`, e.g. linux/amd64 for Cloud Run from an ARM
# Mac), so no emulation is needed.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=unknown
# The worker builds GET /download serves (internal/web/install.go): one per
# machine the one-line install supports, next to the server's own program,
# from the same commit. The list is fixed here, not a build argument, so no
# build can leave a machine out; install_test.go checks it.
# The server's own program is the build for the image's machine, moved rather
# than copied (one copy in the image: the server serves its own program under
# its machine's name). On a machine outside the list (e.g. linux/arm) it's
# built on its own.
RUN mkdir /out && for p in darwin-amd64 darwin-arm64 linux-amd64 linux-arm64; do \
      CGO_ENABLED=0 GOOS=${p%-*} GOARCH=${p#*-} go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/mergepace-$p ./cmd/mergepace || exit 1; \
    done && \
    own=/out/mergepace-${TARGETOS}-${TARGETARCH} && \
    if [ -f "$own" ]; then mv "$own" /mergepace; \
    else CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /mergepace ./cmd/mergepace; fi

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /mergepace /mergepace
COPY --from=build /out/ /
ENV PORT=8080
# Set the secrets at deploy time (docs/hosting.md): the GitHub App ones for
# sign-in, or MERGEPACE_UI_TOKEN and GITHUB_TOKEN for a simple setup. serve
# refuses to listen publicly without sign-in or a password.
EXPOSE 8080
USER nonroot
ENTRYPOINT ["/mergepace", "serve"]

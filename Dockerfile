# Multi-stage build: compile in the Go toolchain image, ship only the
# static binary. The final image has no shell, no source, and no build
# tools, which keeps it small and leaves an attacker almost nothing to
# work with. The tradeoff is operational: with no shell you cannot exec
# into the container to debug, so logs and /healthz carry that job.
FROM golang:1.27 AS build
WORKDIR /src

# Dependencies first, source second, so code changes do not invalidate
# the module download layer. Flagpost currently has no dependencies
# beyond the standard library, but the structure is the habit that
# matters when it grows some.
COPY go.mod ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /flagpost ./cmd/flagpost

FROM scratch
COPY --from=build /flagpost /flagpost
# Run as nobody. The service needs no files and no privileges.
USER 65534:65534
EXPOSE 8080
ENTRYPOINT ["/flagpost"]

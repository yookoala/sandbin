FROM docker.io/library/golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY skill.go ./
COPY skills ./skills
COPY internal ./internal
COPY cmd ./cmd
COPY docs ./docs
# SANDBIN_VERSION stays empty unless a build passes --build-arg (make container does): an empty
# value leaves go build to report what the tree itself knows. The inner quotes survive cmd/go's
# quoted split, so a value with a space and a hash arrives whole.
ARG SANDBIN_VERSION=
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -X \"github.com/yookoala/sandbin/internal/version.Value=${SANDBIN_VERSION}\"" -o /out/sandbin-server ./cmd/sandbin-server

FROM docker.io/library/alpine:3.22
RUN apk add --no-cache mailcap && adduser -D -u 1000 sandbin && mkdir -p /data && chown sandbin:sandbin /data
WORKDIR /data
ENV SANDBIN_DB=/data/sandbin.db
COPY --from=build /out/sandbin-server /usr/local/bin/sandbin-server
USER 1000:1000
EXPOSE 8080
VOLUME /data
ENTRYPOINT ["/usr/local/bin/sandbin-server"]
CMD ["serve", "--db", "/data/sandbin.db"]
# podman drops this line when it builds the default OCI format; deploy/sandbin.container and
# the run command in docs/usages/sandbin-podman.md carry the same probe as --health-cmd,
# which podman always honours.
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/api/health || exit 1

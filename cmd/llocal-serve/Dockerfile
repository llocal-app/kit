# A kit app for one person, behind llocal-serve. Copy this file, Dockerfile.dockerignore and
# compose.yaml into the app's folder (beside llocal.json and go.mod), then:
#
#   docker compose run --rm app llocal-serve passwd
#   docker compose up -d
#
# The build has Go and Node, for an app with a front end to build. llocal-serve is built from
# the kit the app requires, so the two always agree.
ARG GO_IMAGE=golang:1.27.4-trixie
ARG NODE_IMAGE=node:24.22.3-trixie
ARG RUN_IMAGE=debian:trixie-slim

FROM ${NODE_IMAGE} AS node

FROM ${GO_IMAGE} AS build
COPY --from=node /usr/local/bin/ /usr/local/bin/
COPY --from=node /usr/local/lib/node_modules/ /usr/local/lib/node_modules/
WORKDIR /app
COPY . .
RUN go build -o /usr/local/bin/llocal-serve llocal.app/kit/cmd/llocal-serve && llocal-serve build

FROM ${RUN_IMAGE}
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /usr/local/go/lib/time/zoneinfo.zip /usr/local/share/zoneinfo.zip
COPY --from=build /usr/local/bin/llocal-serve /usr/local/bin/
COPY --from=build /app /app
RUN useradd --uid 10001 --home-dir /data --no-create-home --shell /usr/sbin/nologin llocal && mkdir /data && chown llocal /data
USER llocal
WORKDIR /app
ENV ZONEINFO=/usr/local/share/zoneinfo.zip LLOCAL_SERVE_DIR=/data
VOLUME /data
EXPOSE 8370
CMD ["llocal-serve", "-addr", ":8370", "-build=false"]

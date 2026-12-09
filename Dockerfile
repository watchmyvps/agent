# Compila el agente y lo corre en una imagen Debian, parecida a un VPS típico (solo para pruebas locales).
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/watchmyvps-agent ./cmd/watchmyvps-agent

FROM debian:bookworm-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --system --no-create-home --shell /usr/sbin/nologin watchmyvps
COPY --from=build /out/watchmyvps-agent /usr/local/bin/watchmyvps-agent
USER watchmyvps
ENTRYPOINT ["/usr/local/bin/watchmyvps-agent"]

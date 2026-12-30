# Instant Server im Abbild von Jellyfin: gleiches ffmpeg, gleiche Grafiktreiber, gleiche Ordner und Umgebungsvariablen.
# Wer von jellyfin/jellyfin wechselt, ändert nur den Namen des Abbilds; zurück geht es genauso.
ARG JELLYFIN=jellyfin/jellyfin:12.4
# Das Programm entsteht ohne C-Bibliotheken und damit für jede Plattform ohne Emulation.
FROM --platform=$BUILDPLATFORM golang:1.27-trixie AS bau
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY api api
COPY cmd cmd
COPY internal internal
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -p 6 -trimpath -ldflags="-s -w" -o /instant-server ./cmd/instant-server

# Die eigene Oberfläche unter /app, fertig gebaut aus https://git.3dns.eu/dom1nic/JellySwarm_webclient. Für jede Plattform dieselbe.
FROM --platform=$BUILDPLATFORM golang:1.27-trixie AS app
ARG APP=https://git.3dns.eu/dom1nic/JellySwarm_webclient/releases/download/nightly/jellyswarm-web.tar.gz
ADD ${APP} /app.tar.gz
RUN tar -xzf /app.tar.gz -C / --no-same-owner && test -f /jellyswarm-web/index.html

# Programm und Oberfläche allein, für Installationen ohne Docker (Workflow „Server-Programme“, Release „nightly“).
FROM scratch AS programme
COPY --from=bau /instant-server /instant-server
COPY --from=app /jellyswarm-web /jellyswarm-web

FROM ${JELLYFIN}
# Zeichnet Logos im SVG-Format; das mitgelieferte ffmpeg kann das nicht
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends librsvg2-bin >/dev/null && rm -rf /var/lib/apt/lists/*
COPY --from=bau /instant-server /usr/local/bin/instant-server
COPY --from=app /jellyswarm-web /usr/local/bin/jellyswarm-web
# jemalloc bringt nur dem Original etwas
ENV LD_PRELOAD=
# Startet es? Für eine fremde Plattform sähe man es sonst erst beim Nutzer.
RUN /usr/local/bin/instant-server --help >/dev/null 2>&1
HEALTHCHECK --interval=30s --timeout=30s --start-period=20s --retries=3 CMD ["/usr/local/bin/instant-server", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/instant-server"]

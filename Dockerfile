# JellySwarm auf der Grundlage von Jellyfin: gleiches ffmpeg, gleiche Grafiktreiber, gleiche Ordner und Umgebungsvariablen, aber ohne dessen Server.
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

# Vom Original bleiben System, ffmpeg, Treiber, Schriften und die alte Oberfläche; der .NET-Server (180 MB) fällt weg.
FROM ${JELLYFIN} AS original
# Zeichnet Logos im SVG-Format; das mitgelieferte ffmpeg kann das nicht
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends librsvg2-bin >/dev/null && rm -rf /var/lib/apt/lists/* && \
    find /jellyfin -mindepth 1 -maxdepth 1 ! -name jellyfin-web -exec rm -rf {} +

# Gelöschtes verschwindet erst in einem neuen Abbild. Die großen Brocken liegen einzeln, damit sie zugleich laden und bei einer neuen Fassung bleiben.
FROM scratch
COPY --from=original /usr/local /usr/local
COPY --from=original /usr/lib/jellyfin-ffmpeg /usr/lib/jellyfin-ffmpeg
COPY --from=original /usr/share/fonts /usr/share/fonts
COPY --from=original --exclude=usr/local --exclude=usr/lib/jellyfin-ffmpeg --exclude=usr/share/fonts / /
# Wie im Original, ohne LD_PRELOAD (jemalloc bringt nur ihm etwas) und HEALTHCHECK_URL (den Port kennt das Programm selbst)
ENV PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    DEBIAN_FRONTEND=noninteractive LC_ALL=en_US.UTF-8 LANG=en_US.UTF-8 LANGUAGE=en_US:en \
    JELLYFIN_DATA_DIR=/config JELLYFIN_CACHE_DIR=/cache JELLYFIN_CONFIG_DIR=/config/config JELLYFIN_LOG_DIR=/config/log \
    JELLYFIN_WEB_DIR=/jellyfin/jellyfin-web JELLYFIN_FFMPEG=/usr/lib/jellyfin-ffmpeg/ffmpeg XDG_CACHE_HOME=/cache \
    MALLOC_TRIM_THRESHOLD_=131072 NVIDIA_VISIBLE_DEVICES=all NVIDIA_DRIVER_CAPABILITIES=compute,video,utility
EXPOSE 8096
VOLUME /config /cache
COPY --from=bau /instant-server /jellyswarm/jellyswarm
COPY --from=app /jellyswarm-web /jellyswarm/jellyswarm-web
RUN ln -s /jellyswarm/jellyswarm /usr/local/bin/jellyswarm && ln -s /jellyswarm/jellyswarm /usr/local/bin/instant-server
# Startet alles? Für eine fremde Plattform sähe man es sonst erst beim Nutzer.
RUN jellyswarm --help >/dev/null 2>&1 && "$JELLYFIN_FFMPEG" -version >/dev/null && rsvg-convert --version >/dev/null && test -f "$JELLYFIN_WEB_DIR/index.html"
LABEL org.opencontainers.image.title="JellySwarm" \
      org.opencontainers.image.description="Medienserver mit eigener Oberfläche, Ersatz für Jellyfin 12.4 an Ort und Stelle" \
      org.opencontainers.image.url="https://git.3dns.eu/dom1nic/JellySwarm" \
      org.opencontainers.image.source="https://git.3dns.eu/dom1nic/JellySwarm" \
      org.opencontainers.image.documentation="https://git.3dns.eu/dom1nic/JellySwarm/src/branch/main/README.md"
HEALTHCHECK --interval=30s --timeout=30s --start-period=20s --retries=3 CMD ["/jellyswarm/jellyswarm", "healthcheck"]
ENTRYPOINT ["/jellyswarm/jellyswarm"]

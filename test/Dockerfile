# Umgebung zum Bauen und Prüfen (läuft auf PRUEF_HOST, siehe scripts/fern.sh).
FROM golang:1.27-bookworm
RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg librsvg2-bin sqlite3 fonts-dejavu-core && rm -rf /var/lib/apt/lists/*
ENV GOFLAGS=-buildvcs=false CGO_ENABLED=0 GOMODCACHE=/cache/mod GOCACHE=/cache/build
WORKDIR /src

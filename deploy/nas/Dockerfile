# Unser Server im Abbild des Originals: von dort kommen jellyfin-ffmpeg, Treiber und Schriften, und der Rückweg braucht kein anderes Abbild.
FROM jellyfin/jellyfin:12.4
COPY instant-server /usr/local/bin/instant-server
ENV LD_PRELOAD=
HEALTHCHECK --interval=30s --timeout=30s --start-period=20s --retries=3 CMD ["/usr/local/bin/instant-server", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/instant-server"]

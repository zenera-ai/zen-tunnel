FROM gcr.io/distroless/static-debian12:nonroot
ARG TARGETPLATFORM
COPY ${TARGETPLATFORM}/zen-tunnel /usr/local/bin/zen-tunnel
ENV ZEN_TUNNEL_CONFIG=/config/config.json
ENTRYPOINT ["/usr/local/bin/zen-tunnel"]
CMD ["run"]

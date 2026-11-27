FROM gcr.io/distroless/static-debian12:nonroot
COPY hlidskjalf /hlidskjalf
USER nonroot
ENTRYPOINT ["/hlidskjalf"]
CMD ["serve","--config","/etc/hlidskjalf/hub.yaml"]

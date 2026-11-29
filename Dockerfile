FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
ARG TARGETARCH
COPY --chmod=0755 dist/bin/linux/${TARGETARCH}/gitcode-openapi-cli /usr/local/bin/gitcode-openapi-cli
COPY --chmod=0644 dist/gitcode-openapi-cli-*.tar.gz dist/SHA256SUMS /dist/
ENTRYPOINT ["/usr/local/bin/gitcode-openapi-cli"]
CMD ["--help"]

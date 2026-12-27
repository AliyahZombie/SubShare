# After frontend changes, rebuild tracked assets first:
# (cd web && bun install --frozen-lockfile && npm run build)
# Build the server from current sources before building this runtime image:
# CGO_ENABLED=0 go build -trimpath -o dist/subshare-server ./cmd/subshare-server
FROM debian:12-slim
ARG AGY_VERSION=1.5.29
ARG AGY_URL=https://storage.googleapis.com/antigravity-public/antigravity-cli/1.5.29-4984632496750592/linux-x64/cli_linux_x64.tar.gz
ARG AGY_SHA512=c1a8daa2fba8a7e03d2281c524bf48ff8f76d83d8f91b8dda24d9638b913eed3c98a83bc7b2d3e46ca285ce908bc363ac0d04332a37b53ffa24bab989f892c26
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl && rm -rf /var/lib/apt/lists/* && useradd --uid 10001 --create-home subshare
RUN set -eux; test "$AGY_VERSION" = 1.5.29; curl -fsSL "$AGY_URL" -o /tmp/agy.tar.gz; echo "$AGY_SHA512  /tmp/agy.tar.gz" | sha512sum -c -; tar -xzf /tmp/agy.tar.gz -C /usr/local/bin antigravity; mv /usr/local/bin/antigravity /usr/local/bin/agy; chmod 0755 /usr/local/bin/agy; rm /tmp/agy.tar.gz
COPY dist/subshare-server /usr/local/bin/subshare-server
USER 10001:10001
WORKDIR /home/subshare
ENTRYPOINT ["subshare-server"]
CMD ["serve"]

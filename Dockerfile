FROM golang:1.26.4-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=secret,id=build_ca \
    if [ -f /run/secrets/build_ca ]; then export SSL_CERT_FILE=/run/secrets/build_ca; fi; \
    go mod download
COPY *.go ./
COPY web/ ./web/
RUN CGO_ENABLED=0 go build -trimpath -o /out/broker .

FROM debian:bookworm-slim AS broker
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && install -d -m 0750 -o 10001 -g 20001 /sockets/reader \
    && install -d -m 0750 -o 10001 -g 20002 /sockets/operator \
    && install -d -m 0700 -o 10001 -g 10001 /state \
    && install -d -m 0755 /etc/broker
COPY --from=build --chmod=755 /out/broker /usr/local/bin/broker
COPY --chmod=644 demo/broker.json /etc/broker/config.json
COPY --chmod=755 demo/run-broker.sh /usr/local/bin/run-broker
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/run-broker"]

FROM node:22-bookworm-slim AS harness
RUN --mount=type=secret,id=build_ca \
    if [ -f /run/secrets/build_ca ]; then export NODE_EXTRA_CA_CERTS=/run/secrets/build_ca; fi; \
    npm install --global @anthropic-ai/claude-code@2.1.336 && npm cache clean --force
COPY --from=build --chmod=755 /out/broker /usr/local/bin/broker
RUN install -d -m 0755 /etc/broker
COPY --chmod=644 demo/reader.mcp.json /etc/broker/reader.mcp.json
COPY --chmod=644 demo/operator.mcp.json /etc/broker/operator.mcp.json
RUN mkdir /work && chown node:node /work
USER node
WORKDIR /work
ENTRYPOINT ["claude"]

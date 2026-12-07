FROM golang:1.27-bookworm AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY main.go ./
COPY internal ./internal

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/lazzerex-harness-agent .

FROM debian:bookworm-slim

RUN apt-get update && \
    apt-get install -y --no-install-recommends ca-certificates bubblewrap git python3 && \
    rm -rf /var/lib/apt/lists/* && \
    useradd -m -u 1000 -s /bin/sh agent && \
    mkdir -p /workspace && \
    chown agent:agent /workspace

COPY --from=builder /out/lazzerex-harness-agent /usr/local/bin/lazzerex-harness-agent

USER agent
WORKDIR /workspace

ENV AGENT_WORKDIR=/workspace
ENV AGENT_SANDBOX=auto

ENTRYPOINT ["/usr/local/bin/lazzerex-harness-agent"]

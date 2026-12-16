FROM golang:1.23-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
RUN CGO_ENABLED=0 go build -trimpath -o /out/anybot-server ./cmd/server && \
    CGO_ENABLED=0 go build -trimpath -o /out/anybot ./cmd/anybot && \
    CGO_ENABLED=0 go build -trimpath -o /out/anybot-bridge ./cmd/anybot-bridge && \
    CGO_ENABLED=0 go build -trimpath -o /out/anybot-remote ./cmd/anybot-remote

FROM node:22-bookworm-slim AS native
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates python3 python3-venv git curl ffmpeg && rm -rf /var/lib/apt/lists/* && \
    npm install -g @openai/codex@0.166.0
COPY --from=build /out/ /usr/local/bin/

FROM native AS bridge
ENTRYPOINT ["anybot-bridge"]
CMD ["--listen", "0.0.0.0:7070", "--command", "codex"]

FROM native AS bot
COPY runners /opt/anybot/runners
ARG INSTALL_CLAUDE=false
ARG INSTALL_ANTIGRAVITY=false
RUN if [ "$INSTALL_CLAUDE" = true ]; then python3 -m venv /opt/claude-venv && /opt/claude-venv/bin/pip install -r /opt/anybot/runners/claude/requirements.lock; fi && \
    if [ "$INSTALL_ANTIGRAVITY" = true ]; then python3 -m venv /opt/antigravity-venv && /opt/antigravity-venv/bin/pip install -r /opt/anybot/runners/antigravity/requirements.lock; fi
WORKDIR /opt/anybot
ENTRYPOINT ["anybot-server"]
CMD ["--config", "/config/config.yaml", "--env-file", "/config/env"]

FROM node:24-bookworm-slim
ARG AGENT
COPY install.sh /tmp/install.sh
RUN sh /tmp/install.sh "$AGENT" && rm -rf /tmp/install.sh /root/.npm /var/lib/apt/lists/* && useradd -m -u 1001 sandbox
USER sandbox

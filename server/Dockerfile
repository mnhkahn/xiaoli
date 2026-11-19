FROM golang:1.25-bookworm AS go-build

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        gcc \
        libc6-dev \
        libopus-dev \
        libopusfile-dev \
        pkg-config \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /src
COPY go.mod go.sum ./
COPY internal/ internal/
COPY server/go.mod server/go.sum ./server/
WORKDIR /src/server
RUN GOWORK=off go mod download
COPY server/cmd/ cmd/
COPY server/internal/ internal/
ENV CGO_ENABLED=1
RUN GOWORK=off go build -o /out/xiaoli-admin ./cmd/xiaoli-admin

FROM debian:bookworm-slim AS onnxrt

ARG ONNXRUNTIME_VERSION=1.25.1
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl tar \
    && rm -rf /var/lib/apt/lists/*
RUN curl -fsSL -o /tmp/ort.tgz \
        "https://github.com/microsoft/onnxruntime/releases/download/v${ONNXRUNTIME_VERSION}/onnxruntime-linux-x64-${ONNXRUNTIME_VERSION}.tgz" \
    && mkdir -p /opt/onnxruntime \
    && tar -xzf /tmp/ort.tgz -C /opt/onnxruntime --strip-components=1 \
    && rm /tmp/ort.tgz

FROM debian:bookworm-slim AS cyeam-build

# 由部署脚本解析 cyeam-cli 的最新 Git tag 并传入。tag 不变时复用本层缓存。
ARG CYEAM_VERSION
RUN test -n "${CYEAM_VERSION}"
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl tar \
    && rm -rf /var/lib/apt/lists/*

RUN set -eux; \
    mkdir -p /out; \
    echo "cyeam release: ${CYEAM_VERSION}"; \
    cyeam_url="https://github.com/mnhkahn/cyeam-cli/releases/download/${CYEAM_VERSION}/cyeam_Linux_x86_64.tar.gz"; \
    curl -fsSL "$cyeam_url" -o /tmp/cyeam.tgz; \
    tar -xzf /tmp/cyeam.tgz -C /out cyeam; \
    rm /tmp/cyeam.tgz; \
    chmod +x /out/cyeam

FROM golang:1.25-bookworm AS skill-build

ARG XIAOLI_SKILLS="mnhkahn/cyeam-cli https://open.feishu.cn"
ARG XIAOLI_SKILLS_CACHE_BUST=none
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl git tar \
    && curl -fsSL https://deb.nodesource.com/setup_22.x | bash - \
    && apt-get install -y --no-install-recommends nodejs \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /skill-src
RUN set -eux; \
    echo "skills cache bust: ${XIAOLI_SKILLS_CACHE_BUST}"; \
    mkdir -p /skills; \
    for skill in $XIAOLI_SKILLS; do \
        npx -y skills add "$skill" --agent codex --yes --global; \
    done; \
    # 只保留飞书文档相关的 4 个 Skill，其他全删
    for skill in lark-im lark-mail lark-calendar lark-task lark-approval lark-contact lark-vc lark-meeting-summary lark-standup-report lark-minutes lark-note lark-okr lark-slides lark-sheets lark-event lark-apps lark-attendance lark-shared lark-workflow-meeting-summary lark-workflow-standup-report lark-skill-maker; do \
        npx skills remove "$skill" 2>/dev/null || true; \
    done; \
    find /root /home -name SKILL.md -not -path '/skills/*' -print 2>/dev/null | while read -r skill_file; do \
        skill_dir="$(dirname "$skill_file")"; \
        skill_name="$(basename "$skill_dir")"; \
        rm -rf "/skills/$skill_name"; \
        cp -a "$skill_dir" "/skills/$skill_name"; \
    done; \
    find /root /home -name 'skills-lock.json' -not -path '/skills/*' -exec cp {} /skills/ \; 2>/dev/null; \
    count=$(find /skills -name SKILL.md | wc -l); \
    echo "skills installed: $count"

RUN set -eux; \
    mkdir -p /skill-bin; \
    find /skills -path '*/bin/*' -type f -perm /111 -exec cp -a {} /skill-bin/ \; ; \
    find /skill-bin -type f -exec chmod +x {} \;

ARG LARK_CLI_VERSION=latest

RUN set -eux; \
    if [ "${LARK_CLI_VERSION}" = "latest" ]; then \
        npm install -g @larksuite/cli; \
    else \
        npm install -g "@larksuite/cli@${LARK_CLI_VERSION}"; \
    fi; \
    larkbin="$(npm root -g)/@larksuite/cli/bin/lark-cli"; \
    test -x "$larkbin"; \
    cp -a "$larkbin" /skill-bin/lark-cli; \
    chmod +x /skill-bin/lark-cli

FROM debian:bookworm-slim

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates fontconfig fonts-arphic-gbsn00lp fonts-noto-cjk git libopus0 libopusfile0 libstdc++6 poppler-utils antiword \
    && rm -rf /var/lib/apt/lists/*

RUN set -eux; \
    mkdir -p /usr/local/share/fonts/chinese; \
    cp /usr/share/fonts/truetype/arphic-gbsn00lp/gbsn00lp.ttf /usr/local/share/fonts/chinese/gbsn00lp.ttf; \
    fc-cache -f

COPY --from=onnxrt /opt/onnxruntime/lib/libonnxruntime.so* /usr/local/lib/
RUN ldconfig

COPY --from=go-build /out/xiaoli-admin /usr/local/bin/xiaoli-admin
COPY --from=skill-build /skill-bin/ /usr/local/bin/
COPY --from=cyeam-build /out/cyeam /usr/local/bin/cyeam
COPY --from=skill-build /skills /opt/xiaoli/skills
COPY --from=skill-build /usr/bin/node /usr/local/bin/node
COPY --from=skill-build /usr/lib/node_modules /usr/local/lib/node_modules
RUN ln -sf /usr/local/lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
    && ln -sf /usr/local/lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx
RUN set -eux; \
    fc-cache -f; \
    printf '# 中文字体检查\n\n你好，Claude Code。\n' > /tmp/cyeam-font-check.md; \
    cyeam pdf /tmp/cyeam-font-check.md -o /tmp/cyeam-font-check.pdf --pretty; \
    test -s /tmp/cyeam-font-check.pdf; \
    rm -f /tmp/cyeam-font-check.md /tmp/cyeam-font-check.pdf
RUN mkdir -p /root/.config && if [ -f /opt/xiaoli/skills/skills-lock.json ]; then cp /opt/xiaoli/skills/skills-lock.json /root/.config/skills-lock.json; fi
COPY server/AGENT.md /opt/xiaoli/AGENT.md
COPY server/settings.json /opt/xiaoli/settings.json
COPY server/agents/ /opt/xiaoli/agents/
COPY server/.cyeam/ /root/.cyeam/

WORKDIR /data

ENV TZ=Asia/Shanghai
ENV XIAOLI_ADMIN_HOST=0.0.0.0
ENV XIAOLI_ADMIN_PORT=8080
ENV XIAOLI_DIRECT_DEVICE_SERVER=true
ENV XIAOLI_ONNXRUNTIME_PATH=/usr/local/lib/libonnxruntime.so
ENV XIAOLI_REPO_URL=github.com/mnhkahn/xiaoli

EXPOSE 8080

CMD ["/usr/local/bin/xiaoli-admin"]

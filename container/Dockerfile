# syntax=docker/dockerfile:1
#
# The agent CLIs and hacker tools below float on their latest release; rebuild the
# image to pick up fixes. Pin a version if you need a reproducible image.

FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS kerbrute

ARG TARGETOS
ARG TARGETARCH
RUN apk add --no-cache git
RUN --mount=type=secret,id=github_token \
    GITHUB_TOKEN="$(cat /run/secrets/github_token 2>/dev/null || true)" && \
    tag=$(wget -qO- ${GITHUB_TOKEN:+--header="Authorization: Bearer $GITHUB_TOKEN"} https://api.github.com/repos/ropnop/kerbrute/releases/latest | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -1) && \
    test -n "$tag" && \
    git clone --depth 1 --branch "$tag" https://github.com/ropnop/kerbrute.git /src
WORKDIR /src
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -o /kerbrute .

# The asset tools the dispatcher registers as a built-in MCP server.
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS cairn-mcp-assets

ARG TARGETOS
ARG TARGETARCH

WORKDIR /src
COPY ./mcp-assets/go.mod ./
RUN go mod download
COPY ./mcp-assets ./
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /cairn-mcp-assets ./cmd/cairn-mcp-assets

FROM kalilinux/kali-rolling:latest

ARG TARGETARCH

RUN apt update && \
    apt -y install kali-linux-headless && \
    apt clean && \
    rm -rf /var/lib/apt/lists/*

RUN useradd -m -s /bin/bash kali && \
    echo "kali ALL=(ALL) NOPASSWD:ALL" >> /etc/sudoers
USER kali

RUN sudo apt update && \
    sudo apt install -y bsdextrautils npm jq iputils-ping sshpass ncat rlwrap \
    nftables iptables \
    bloodyad coercer enum4linux-ng pwncat chisel-common-binaries \
    dirsearch yq krb5-user gitleaks naabu nikto netexec adb && \
    sudo apt install -y cmake build-essential python3-dev pkg-config && \
    sudo apt clean && \
    sudo rm -rf /var/lib/apt/lists/* && \
    pip3 install pwntools pymongo --break-system-packages && \
    sudo npm install -g @playwright/cli@latest && \
    cd /tmp && playwright-cli install

RUN --mount=type=secret,id=github_token,mode=0444 \
    cd /tmp && \
    GITHUB_TOKEN="$(cat /run/secrets/github_token 2>/dev/null || true)" && \
    latest() { wget -qO- ${GITHUB_TOKEN:+--header="Authorization: Bearer $GITHUB_TOKEN"} "https://api.github.com/repos/$1/releases/latest" | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -1; } && \
    KATANA="$(latest projectdiscovery/katana)" && NUCLEI="$(latest projectdiscovery/nuclei)" && \
    DALFOX="$(latest hahwul/dalfox)" && \
    test -n "$KATANA" && test -n "$NUCLEI" && test -n "$DALFOX" && \
    case "$TARGETARCH" in amd64) DALFOX_ARCH=x86_64 ;; arm64) DALFOX_ARCH=aarch64 ;; *) DALFOX_ARCH="$TARGETARCH" ;; esac && \
    wget -q "https://github.com/projectdiscovery/katana/releases/download/${KATANA}/katana_${KATANA#v}_linux_${TARGETARCH}.zip" -O katana.zip && \
    wget -q "https://github.com/projectdiscovery/nuclei/releases/download/${NUCLEI}/nuclei_${NUCLEI#v}_linux_${TARGETARCH}.zip" -O nuclei.zip && \
    wget -q "https://github.com/hahwul/dalfox/releases/download/${DALFOX}/dalfox-${DALFOX}-linux-${DALFOX_ARCH}.tar.gz" -O dalfox.tar.gz && \
    wget -q "https://github.com/BishopFox/cloudfox/releases/latest/download/cloudfox-linux-${TARGETARCH}.zip" -O cloudfox.zip && \
    git clone --depth 1 "https://github.com/projectdiscovery/nuclei-templates.git" /home/kali/.local/nuclei-templates && \
    unzip -q katana.zip katana && sudo mv katana /usr/local/bin/ && \
    unzip -q nuclei.zip nuclei && sudo mv nuclei /usr/local/bin/ && \
    tar -xzf dalfox.tar.gz && sudo install -m 0755 "dalfox-${DALFOX}-linux-${DALFOX_ARCH}/dalfox" /usr/local/bin/dalfox && \
    unzip -q cloudfox.zip cloudfox/cloudfox && sudo mv cloudfox/cloudfox /usr/local/bin/ && \
    nuclei -ut && \
    sudo rm -rf /tmp/*

RUN mkdir -p /home/kali/knowledges && cd /home/kali/knowledges && \
    git clone --depth=1 https://github.com/swisskyrepo/PayloadsAllTheThings.git && \
    git clone --depth=1 https://github.com/swisskyrepo/InternalAllTheThings.git && \
    git clone --depth=1 https://github.com/HackTricks-wiki/hacktricks.git && \
    git clone --depth=1 https://github.com/HackTricks-wiki/hacktricks-cloud.git

RUN mkdir -p /home/kali/tools && cd /home/kali/tools && \
    wget -q "https://github.com/frohoff/ysoserial/releases/download/v0.0.6/ysoserial-all.jar" -O ysoserial.jar && \
    git clone --depth=1 https://github.com/ticarpi/jwt_tool.git && \
    cd jwt_tool && pip3 install -r requirements.txt --break-system-packages && \
    git clone --depth=1 https://github.com/IOActive/jdwp-shellifier.git

RUN mkdir -p /home/kali/pocs && cd /home/kali/pocs && \
    git clone --depth=1 https://github.com/iSee857/CVE-PoC.git && \
    git clone --depth=1 https://github.com/zhzyker/exphub.git && \
    git clone --depth=1 https://github.com/passwa11/2023Hvv_.git && \
    git clone --depth=1 https://github.com/Threekiii/Awesome-POC.git && \
    git clone --depth=1 https://github.com/vulhub/vulhub.git

RUN sudo apt update && \
    sudo apt install -y ripgrep fd-find && \
    sudo ln -sf "$(command -v fdfind)" /usr/local/bin/fd && \
    sudo apt clean && \
    sudo rm -rf /var/lib/apt/lists/* && \
    sudo rm -rf /tmp/*    
RUN pip3 install tccli awscli --break-system-packages && \
    sudo bash -c "$(curl -fsSL https://aliyuncli.alicdn.com/install.sh)"

RUN sudo npm install -g @openai/codex@latest
RUN sudo npm install -g --allow-scripts=@anthropic-ai/claude-code @anthropic-ai/claude-code@latest
RUN sudo npm install -g @earendil-works/pi-coding-agent@latest

COPY --chmod=0755 --from=kerbrute /kerbrute /usr/local/bin/kerbrute
COPY --chmod=0755 --from=cairn-mcp-assets /cairn-mcp-assets /usr/local/bin/cairn-mcp-assets
RUN mkdir -p /home/kali/.config/nuclei && \
    echo >> /home/kali/.config/nuclei/config.yaml && \
    echo "disable-update-check: true" >> /home/kali/.config/nuclei/config.yaml && \
    echo "update-template-dir: /home/kali/.local/nuclei-templates" >> /home/kali/.config/nuclei/config.yaml && \
    rm -rf /home/kali/nuclei-templates
RUN sudo rm -rf /usr/lib/llvm-*/build && \
    sudo chmod o+rx /usr/lib/mysql/plugin/auth_pam_tool_dir /etc/ssl/private
RUN printf '%s\n' 'PS1="${PS1%\\n*} \[\033[0;36m\]\D{%y-%m-%d} - \t\[\033[;32m\]\n${PS1##*\\n}"' >> /home/kali/.bashrc && \
    mkdir -p /home/kali/.claude /home/kali/.codex /home/kali/.pi /home/kali/workspace/.pi && \
    cd /home/kali/workspace && git init
ENV TZ=Asia/Shanghai
ENV PLAYWRIGHT_MCP_BROWSER=chromium
ENV CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1
# Experimental Code Mode: Claude writes one JavaScript snippet per batch of tool calls.
ENV CLAUDE_CODE_EXPERIMENTAL_CODE_MODE=1
ENV PYTHONUNBUFFERED=1

COPY --chown=kali:kali ./.agents /home/kali/workspace/.agents
COPY --chown=kali:kali ./.agents /home/kali/workspace/.claude
COPY --chown=kali:kali ./AGENTS.md /home/kali/workspace/AGENTS.md
COPY --chown=kali:kali ./AGENTS.md /home/kali/workspace/CLAUDE.md

WORKDIR /home/kali/workspace

RUN claude --version && \
    codex --version && \
    pi --version && \
    kerbrute version && \
    test -x /usr/local/bin/cairn-mcp-assets
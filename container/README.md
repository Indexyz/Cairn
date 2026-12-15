```
docker build . -t cairn-worker-container
```
The agent CLIs (Claude Code, Codex, Pi), the hacker tools from GitHub releases
(katana, nuclei, dalfox, cloudfox, kerbrute) and the Kali packages all resolve to
their latest release at build time, so a rebuild is how you pick up upstream
fixes. Pin a version in the `Dockerfile` if you need byte-reproducible images.

Pass `--secret id=github_token,env=GITHUB_TOKEN` to lift the anonymous GitHub
API rate limit used to resolve the release tags; the publish workflow forwards
its token as a BuildKit secret so it never lands in image layer metadata.

The image also carries `cairn-mcp-assets`, the built-in MCP server the dispatcher
registers for every task. It runs as a stdio child of the agent CLI and needs
`CAIRN_SERVER_URL`, `CAIRN_PROJECT_ID` and `CAIRN_TOKEN`, which the dispatcher
injects per task. In `execution: local` mode the binary has to be on the host
`PATH` instead (or point `CAIRN_ASSETS_MCP_COMMAND` at it); set
`CAIRN_ASSETS_MCP=off` on a worker to skip the asset tools entirely.

`CAIRN_SERVER_URL` is the `server:` value from dispatch.yaml, so that URL must
also be reachable from inside the worker container — use the host IP or
`host.docker.internal` when the dispatcher itself runs in Docker, and keep that
host in the project network allowlist (the dispatcher adds it automatically).

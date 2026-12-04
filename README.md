# pig-hermes

Unofficial Go Piglet ports of [NousResearch/hermes-agent](https://github.com/NousResearch/hermes-agent) (`v0.23.6`, `pig-hermes`) and [rlaope/oh-my-hermes](https://github.com/rlaope/oh-my-hermes) (`v5.0.1`, `oh-my-hermes-pig`) for [PiG](https://github.com/MichaelKinsy/PiG) v0.9.0+.

Neither Piglet is affiliated with or endorsed by Nous Research or the `oh-my-hermes` contributors. Both upstreams are MIT-licensed; see [`LICENSE`](LICENSE), each component's `CREDITS.md`, `provenance.json`, and `licenses/` directory for full attribution and pinned upstream commits.

## Layout

- `piglets/pig-hermes/` — `pig-hermes` Piglet manifest, system prompt, fullscreen ANSI frontend (`frontend/`), `PARITY.md`, and differential proof harness (`proof/`).
- `piglets/oh-my-hermes-pig/` — `oh-my-hermes-pig` Piglet manifest extending `local:../pig-hermes/piglet.yaml`, `PARITY.md`, and proof harness.
- `components/pig-hermes/` — Go extension implementing Hermes tools, bounded memory, skills, session search, delegation, cron, web/MCP, live Python plugin bridge, slash commands, and CLI subcommands.
- `components/pig-hermes-core/` — Shared Go library module used by `pig-hermes` and derived Piglets such as `oh-my-hermes-pig`.
- `components/oh-my-hermes/` — Go extension and workflow skills adding OMH roles, category model routing, DAG/team orchestration, durable loops, evidence-gated completion dossiers, and fullscreen views.

## Build & Run

Requires Go 1.26+ and a `pig` v0.9.0+ binary with `PIG_SOURCE_ROOT` pointing at a matching PiG source checkout.

PiG's manifest validator requires local `packages:` entries to stay inside each Piglet directory. Stage both Piglets into `dist/staged/` (copying `components/*` into each Piglet's `packages/` directory and rewriting `local:../../components/<name>` to `local:./packages/<name>`), then validate and build:

```bash
# Stage both Piglets
rm -rf dist/staged
mkdir -p dist/staged/piglets
cp -R piglets/pig-hermes dist/staged/piglets/pig-hermes
cp -R piglets/oh-my-hermes-pig dist/staged/piglets/oh-my-hermes-pig
mkdir -p dist/staged/piglets/pig-hermes/packages dist/staged/piglets/oh-my-hermes-pig/packages
cp -R components/pig-hermes-core dist/staged/piglets/pig-hermes/packages/pig-hermes-core
cp -R components/pig-hermes dist/staged/piglets/pig-hermes/packages/pig-hermes
cp -R components/oh-my-hermes dist/staged/piglets/oh-my-hermes-pig/packages/oh-my-hermes
sed -i.bak 's|local:\.\./\.\./components/|local:./packages/|g' \
  dist/staged/piglets/pig-hermes/piglet.yaml \
  dist/staged/piglets/oh-my-hermes-pig/piglet.yaml
rm -f dist/staged/piglets/*/piglet.yaml.bak

# Validate both manifests
pig piglet validate dist/staged/piglets/pig-hermes/piglet.yaml
pig piglet validate dist/staged/piglets/oh-my-hermes-pig/piglet.yaml

# Build fused single binaries for the host target (e.g. darwin/arm64 or linux/amd64)
HOST_TARGET="$(go env GOOS)/$(go env GOARCH)"
PIG_SOURCE_ROOT=/path/to/PiG pig piglet build dist/staged/piglets/pig-hermes/piglet.yaml \
  --format binary --targets "$HOST_TARGET" --out dist/bin/pig-hermes
PIG_SOURCE_ROOT=/path/to/PiG pig piglet build dist/staged/piglets/oh-my-hermes-pig/piglet.yaml \
  --format binary --targets "$HOST_TARGET" --out dist/bin/oh-my-hermes-pig
# Run
./dist/bin/pig-hermes
./dist/bin/oh-my-hermes-pig
```

## License

MIT — see [`LICENSE`](LICENSE). Upstream license texts and provenance metadata live under `piglets/*/licenses/`, `components/*/licenses/`, and `*/provenance.json`.

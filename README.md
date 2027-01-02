<p align="center">
  <img src="https://raw.githubusercontent.com/Pi-in-Go/pig-hermes/main/assets/card.webp" alt="pig-hermes — PiG Piglet" width="100%">
</p>

<h1 align="center">pig-hermes</h1>

<p align="center">
  Unofficial Go Piglet ports of Hermes Agent and oh-my-hermes for PiG.
</p>

<p align="center">
  <a href="https://github.com/Pi-in-Go/pig-hermes/actions/workflows/ci.yml"><img src="https://github.com/Pi-in-Go/pig-hermes/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <img src="https://img.shields.io/badge/Go-1.26+-00ADD8" alt="Go: 1.26+">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-blue" alt="License: MIT"></a>
  <br>
  <a href="https://github.com/NousResearch/hermes-agent"><img src="https://img.shields.io/badge/Upstream-hermes--agent%20v1.1.2-8A2BE2" alt="Upstream: hermes-agent v1.1.2"></a>
  <a href="https://pi-in-go.dev"><img src="https://img.shields.io/badge/PiG-pi--in--go.dev-25c99b" alt="PiG: pi-in-go.dev"></a>
</p>

---

`pig-hermes` ports [NousResearch/hermes-agent](https://github.com/NousResearch/hermes-agent) (`v1.1.2`) and [rlaope/oh-my-hermes](https://github.com/rlaope/oh-my-hermes) (`v7.0.3`, `oh-my-hermes-pig`) to [PiG](https://github.com/Pi-in-Go/PiG) as fused Go binaries with fullscreen terminal and native [Tern](https://stencil.so/tern) frontends.

## Build and run

Requires Go 1.26+ and a matching `pig` binary with `PIG_SOURCE_ROOT` pointing at a PiG checkout.

```sh
rm -rf dist/staged
mkdir -p dist/staged/piglets/pig-hermes/packages dist/staged/piglets/oh-my-hermes-pig/packages
cp -R piglets/pig-hermes/. dist/staged/piglets/pig-hermes/
cp -R piglets/oh-my-hermes-pig/. dist/staged/piglets/oh-my-hermes-pig/
cp -R components/pig-hermes-core dist/staged/piglets/pig-hermes/packages/pig-hermes-core
cp -R components/pig-hermes dist/staged/piglets/pig-hermes/packages/pig-hermes
cp -R components/oh-my-hermes dist/staged/piglets/oh-my-hermes-pig/packages/oh-my-hermes
sed -i.bak 's|local:\.\./\.\./components/|local:./packages/|g' \
  dist/staged/piglets/pig-hermes/piglet.yaml \
  dist/staged/piglets/oh-my-hermes-pig/piglet.yaml
rm -f dist/staged/piglets/*/piglet.yaml.bak

pig piglet validate dist/staged/piglets/pig-hermes/piglet.yaml
pig piglet validate dist/staged/piglets/oh-my-hermes-pig/piglet.yaml

HOST_TARGET="$(go env GOOS)/$(go env GOARCH)"
PIG_SOURCE_ROOT=/path/to/PiG pig piglet build dist/staged/piglets/pig-hermes/piglet.yaml \
  --format binary --targets "$HOST_TARGET" --out dist/bin/pig-hermes
PIG_SOURCE_ROOT=/path/to/PiG pig piglet build dist/staged/piglets/oh-my-hermes-pig/piglet.yaml \
  --format binary --targets "$HOST_TARGET" --out dist/bin/oh-my-hermes-pig
```

## Layout

```text
piglets/pig-hermes/          pig-hermes manifest, prompt, terminal + Tern frontend, PARITY.md, proof/
piglets/oh-my-hermes-pig/    oh-my-hermes-pig manifest extending pig-hermes, PARITY.md
components/pig-hermes/       Go extension (tools, memory, skills, sessions, delegation, cron, web/MCP)
components/pig-hermes-core/  Shared Go library for pig-hermes and derived Piglets
components/oh-my-hermes/     Go extension and workflow skills (roles, routing, DAG/team orchestration)
```

## Tern and opt-outs

Inside a direct [Tern](https://stencil.so/tern) pane (`TERM_PROGRAM=tern`, no multiplexer), `pig-hermes` renders natively through the Tern Surface Protocol (welcome card, tool cards, diffs, session sidebar, checklists, overlays) and falls back to its ANSI frontend outside Tern.

- `PIG_TUI_NATIVE=0` or `TERN_TSP=0`: disable native Tern drawing and use the ANSI frontend.
- `PIG_HERMES_STOCK_TUI=1`: fall back to PiG's stock TUI while keeping the extension active.

## Upstream and license

Unofficial ports; not affiliated with or endorsed by Nous Research or the `oh-my-hermes` contributors. Licensed under [MIT](LICENSE); upstream licenses and pinned commits are in `components/*/provenance.json`, `components/*/CREDITS.md`, and `components/*/licenses/`.

## Trademark

PiG is an independent project inspired by Pi. Pi is a trademark of Earendil Inc. PiG is not affiliated with, endorsed by, or sponsored by Earendil Inc.

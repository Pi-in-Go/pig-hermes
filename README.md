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

## Tern

When run directly inside a [Tern](https://stencil.so/tern) terminal pane (`TERM_PROGRAM=tern` with no multiplexer such as `TMUX`, `STY`, `ZELLIJ`, or `HERDR_ENV` in between and Tern's "Native program surfaces" enabled), `pig-hermes` draws natively through the Tern Surface Protocol (TSP) via `pig-tern/frontend`. Outside Tern—or if Tern does not answer the hello or closes the surface mid-run—it transparently falls back to `pig-hermes`'s fullscreen ANSI frontend.

### What is native

- **Brand & welcome**: `☤ pig-hermes` welcome card (`card[hermes.welcome]`) with shortcut hints and, once `WelcomeData` arrives, a `kv` summary of profile, session ID, workspace, active tools/toolsets, skills, and connected MCP servers.
- **Tool cards, diffs & grouping**: `terminal`/`bash` map to `shell[hermes.tool.terminal]`; `patch`/`edit`/`write_file`/`write` map to `tool` with `diff` children and `+N −M` counts; `todo_list` maps to `checklist[hermes.tool.todo_list]`; `delegate_task` maps to `agent[hermes.tool.delegate_task]`; `read_file`, `search_files`, `process_manage`, `clarify`, `memory`, `skills_list`, `skill_view`, `skill_manage`, `session_search`, `web_search`, `web_extract`, `browser_exec`, `execute_code`, `cronjob_manage`, `vision_analyze`, `image_generate`, and `text_to_speech` map to `tool` cards with Hermes titles and targets. Consecutive read/search/lookup calls fold into a collapsible `tool[hermes.group.trail]` ("Tool calls") summary.
- **Session sidebar**: on panes ≥ 100 columns, a right-docked `overlay[hermes.sidebar]` displays live session/model/reasoning/profile/workspace/branch/YOLO/focus/worktree/goal/compactions/bg-tasks/battery (`kv`), context usage (`meter`), and tools/skills/MCP inventory (`kv`) from `Footer`, `ChromeState`, and `WelcomeData`.
- **Structured transcript, forms & dock**: compaction notices render as `rule[hermes.compaction]` dividers and stock PiG boot "hid N tools" toasts are suppressed; settled `AssistantTurn` nodes append a `text[hermes.turn.footer]` (`model · reasoning · duration`); single-choice approval/clarify `FormCard` prompts render as numbered `card[hermes.form]` choices wired to `Env.SubmitForm`; the working row (`row[hermes.working]`) shows a braille spinner, elapsed timer, and `Stop` button wired to `Env.Interrupt`; idle post-turn receipts (`text[hermes.receipt]`) show model, reasoning, duration, and context left; `FooterFilter` strips internal `__HERMES_*` machine-state entries from Tern's status strip; `DockLinesMapper` renders `hermes_todo_dock` as `checklist[hermes.dock.todo]` and Hermes's `/queue` prompt list (`hermes_queue_dock`) as `card[hermes.dock.queue]` + `list` (distinct from PiG's own steering/follow-up queue, which `pig-tern` draws separately from `Frame.QueuedMessages`), while hiding `hermes_chrome_state`, `hermes_welcome_data`, and `hermes_input_rule`; standard `fe.Selector`, `fe.Settings`, and `Editor.Autocomplete` render via `pig-tern`'s native pickers, prefs sheet, and caret-anchored autocomplete overlay.
- **Overlays (`OverlayMapper`)**: paged commands (`/diff`, `/whoami`, `/config`, `/tools`, `/status`, …) decode `__HERMES_OVERLAY_B64__` into `overlay[hermes.overlay.pager]` (`diff` for `/diff`, wrapped `code` for other pagers) showing the live `Offset..Offset+PageSize` slice, title, keybind hint, and a clickable `Close` button (`ctx.Dismiss`); `/model` (3-step), `/sessions`, and `/skills` decode into native `overlay` + `list` mirrors with clickable `Close`/`Back` (`ctx.Dismiss`) and stage-appropriate `Open`/`Next`/`Confirm`/`New session` (`ctx.Confirm`, omitted on pagers and `/skills` actions where Enter pages or goes back). List rows stay display-only and keyboard-driven (while open, Tern releases editor focus so keys pass through directly to PiG, returning focus on close). The clickable `Close`/`Confirm` overlay buttons require a PiG host at or after commit `50547432fc` (the frontend cannot detect older hosts, which silently ignore those actions).

### What is not drawn natively

- **`/agents` overlay**: `agentsOverlayComponent` emits readable plain ANSI text (no `__HERMES_OVERLAY__` marker), so `OverlayMapper` returns `ok=false` and `pig-tern`'s default `overlay` card displays its readable text with full keyboard control.

### Opt-outs

- `PIG_TUI_NATIVE=0` (or `TERN_TSP=0`): disables native Tern drawing and keeps `pig-hermes`'s ANSI frontend inside Tern.
- `PIG_HERMES_STOCK_TUI=1`: declines both native Tern and `pig-hermes`'s ANSI frontend, falling back to PiG's stock TUI.

## License

MIT — see [`LICENSE`](LICENSE). Upstream license texts and provenance metadata live under `piglets/*/licenses/`, `components/*/licenses/`, and `*/provenance.json`.

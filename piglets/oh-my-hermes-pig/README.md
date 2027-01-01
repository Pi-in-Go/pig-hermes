<p align="center">
  <img src="https://raw.githubusercontent.com/Pi-in-Go/pig-hermes/main/assets/card.webp" alt="pig-hermes — PiG Piglet" width="100%">
</p>

# oh-my-hermes-pig

An unofficial Go homage to **`rlaope/oh-my-hermes`** (`v7.0.3`) layered cleanly onto **`pig-hermes`** via `extends: local:../pig-hermes/piglet.yaml` in a single fused Go Piglet binary on PiG 1.0.0.

> Unofficial and not affiliated with `oh-my-hermes` contributors, Nous Research, or `oh-my-openagent`. Pinned against `rlaope/oh-my-hermes` commit `b5405a729c652b66f3723989d912e53bb470446a`.

## Architecture (`extends:` Composition)

`oh-my-hermes-pig` duplicates zero code from `pig-hermes`. It inherits all Hermes tools, Hermes slash commands, 3-tier system prompt, and `pig-mcp-adapter` from `pig-hermes v1.1.2`, and plugs into `components/pig-hermes-core` seams:
- `delegation.RegisterRouteResolver` → category/identity model-chain routing (`omh_delegate_route`)
- `memory.RegisterGlobalProvider` → `OmhMemoryProvider` episodic prefetch & provenance (`omh_remember`)
- `todo.Default()` → unified session checklist (`omh_todo` + `todo_list`)
- `usage.Default()` & `events.ChannelSubagentStart`/`Stop` → live delegation ledger & `omh_run_summary`
- `cli.RegisterSubcommand` → composable headless CLI subcommands (`hud`, `model-chains`, `dag`, `omh-doctor`, `recommend`, `probe`, `omh-setup`, `quickstart`)
- `sdk.SystemPromptSections.Set` → appends `omh_awareness`, `omh_delegation_protocol`, `omh_main_calibration` alongside `hermes_*`

## v7.0.3 Surface

- **Consolidated tools:** 12 canonical `omh_*` tools (`omh_dag` covers DAGs plus `team_create`/`team_status`/`team_record`/`team_list`; `omh_status` covers runtime status plus `minimal|focused|full` HUD telemetry) and 4 opt-in `lsp_*` tools. The 12 retired v6 plugin tools are no longer registered.
- **Commands:** `/dag`, `/bots`, `/omh-model`, `/omh-hud`, `/omh-theme`, `/omh-status`, `/ulw`, plus v7 `/places`, `/inbox`, `/signals`, `/artifacts`, and `/handover`.
- **Settings:** reads `plugins.entries.omh.settings.{main_session,card_contract,card_review}` and `delegation.backend: omh` from Hermes `config.yaml`; exposed by `omh_status`, `/handover`, and `/omh-status`, with `main_session: free`, `card_contract`, and `card_review` reflected in the main calibration prompt.

## Build

```sh
npm run generate && npm run check
PIG_SOURCE_ROOT=/path/to/PiG PIG_BIN=/path/to/pig npm run build:piglet -- oh-my-hermes-pig
```

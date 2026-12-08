# pig-hermes Parity Scoreboard

**Strict identical: 8 / 120**  
**Identical apart from the name: 89 / 120**

A scenario is *identical apart from the name* when every differing line contains a product name, version, or tagline token and both sides match after deleting those tokens and collapsing runs of spaces on that line alone.

| Scenario | Keys / Trigger | Size | Diff lines | Strict | Other lines | Apart from name | Notes |
|---|---|---|---:|---|---:|---|---|
| `startup_git_122x40` | (none, git-repo) | 122x40 | 4 | no | 0 | yes |  |
| `startup_git_80x24` | (none, git-repo) | 80x24 | 0 | yes | 0 | yes |  |
| `startup_empty_122x40` | (none, empty-dir) | 122x40 | 4 | no | 0 | yes |  |
| `startup_empty_80x24` | (none, empty-dir) | 80x24 | 0 | yes | 0 | yes |  |
| `startup_home_122x40` | (none, ~) | 122x40 | 4 | no | 0 | yes |  |
| `startup_home_80x24` | (none, ~) | 80x24 | 0 | yes | 0 | yes |  |
| `theme_ares` | skin: ares | 122x40 | 10 | no | 6 | no |  |
| `theme_mono` | skin: mono | 122x40 | 4 | no | 0 | yes |  |
| `key_slash_menu` | `/` | 122x40 | 2 | no | 0 | yes |  |
| `key_slash_scroll` | `/` + 5×Down | 122x40 | 4 | no | 2 | no |  |
| `key_slash_filter_mo` | `/mo` | 122x40 | 2 | no | 0 | yes |  |
| `key_slash_esc` | `/` + Esc | 122x40 | 2 | no | 0 | yes |  |
| `key_file_mention` | `@not` | 122x40 | 4 | no | 0 | yes |  |
| `key_shell_mode` | `!echo hi` | 122x40 | 4 | no | 0 | yes |  |
| `key_quick_help` | `?` | 122x40 | 4 | no | 0 | yes |  |
| `key_quick_help_esc` | `?` + Esc | 122x40 | 4 | no | 0 | yes |  |
| `key_palette_ctrl_p` | Ctrl+P | 122x40 | 4 | no | 0 | yes |  |
| `key_palette_move_esc` | Ctrl+P + 2×Down + Esc | 122x40 | 4 | no | 0 | yes |  |
| `picker_model` | `/model` + Enter | 122x40 | 32 | no | 30 | no |  |
| `picker_model_down` | `/model` + Enter + Down | 122x40 | 32 | no | 30 | no |  |
| `picker_skin` | `/skin` + Enter | 122x40 | 4 | no | 0 | yes |  |
| `picker_sessions` | `/sessions` + Enter | 122x40 | 4 | no | 0 | yes |  |
| `picker_tools` | `/tools` + Enter | 122x40 | 66 | no | 66 | no |  |
| `picker_approvals` | `/approvals` + Enter | 122x40 | 4 | no | 0 | yes |  |
| `cmd_help` | `/help` + Enter | 122x40 | 0 | yes | 0 | yes |  |
| `cmd_help_scroll` | `/help` + Enter + 10×Down | 122x40 | 0 | yes | 0 | yes |  |
| `cmd_help_filter` | `/help model` + Enter | 122x40 | 0 | yes | 0 | yes |  |
| `cmd_help_skills` | `/help skills` + Enter | 122x40 | 0 | yes | 0 | yes |  |
| `cmd_status` | `/status` | 122x40 | 34 | no | 32 | no | upstream 70-char local-<sha> session ID widens box vs PiG 36-char UUID |
| `cmd_context` | `/context` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_config` | `/config` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_version` | `/version` | 122x40 | 6 | no | 2 | no |  |
| `cmd_profile` | `/profile` | 122x40 | 6 | no | 0 | yes |  |
| `cmd_whoami` | `/whoami` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_usage` | `/usage` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_insights` | `/insights` | 122x40 | 4 | no | 2 | no |  |
| `cmd_toolsets` | `/toolsets` | 122x40 | 76 | no | 76 | no |  |
| `cmd_skills` | `/skills` | 122x40 | 2 | no | 0 | yes |  |
| `cmd_bundles` | `/bundles` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_memory` | `/memory` | 122x40 | 26 | no | 22 | no |  |
| `cmd_plugins` | `/plugins` | 122x40 | 10 | no | 6 | no |  |
| `cmd_platforms` | `/platforms` | 122x40 | 2 | no | 0 | yes |  |
| `cmd_diff` | `/diff` | 122x40 | 2 | no | 0 | yes |  |
| `cmd_diff_stat` | `/diff --stat` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_reasoning` | `/reasoning` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_fast` | `/fast` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_personality` | `/personality` | 122x40 | 6 | no | 2 | no |  |
| `cmd_yolo` | `/yolo` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_verbose` | `/verbose` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_statusbar` | `/statusbar` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_timestamps` | `/timestamps` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_battery` | `/battery` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_focus` | `/focus` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_footer` | `/footer` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_busy` | `/busy` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_autoprune` | `/autoprune` | 122x40 | 10 | no | 4 | no |  |
| `cmd_indicator` | `/indicator` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_voice` | `/voice` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_wake` | `/wake` | 122x40 | 8 | no | 4 | no |  |
| `cmd_codex_runtime` | `/codex-runtime` | 122x40 | 60 | no | 60 | no |  |
| `cmd_history` | `/history` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_save` | `/save` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_agents` | `/agents` | 122x40 | 0 | yes | 0 | yes |  |
| `cmd_queue` | `/queue` | 122x40 | 6 | no | 0 | yes |  |
| `cmd_goal` | `/goal` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_subgoal` | `/subgoal` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_heartbeat` | `/heartbeat` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_loop` | `/loop` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_rollback` | `/rollback` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_snapshot` | `/snapshot` | 122x40 | 14 | no | 10 | no |  |
| `cmd_worktree` | `/worktree` | 122x40 | 14 | no | 10 | no |  |
| `cmd_journey` | `/journey` | 122x40 | 44 | no | 44 | no |  |
| `cmd_cron` | `/cron` | 122x40 | 2 | no | 0 | yes |  |
| `cmd_suggestions` | `/suggestions` | 122x40 | 60 | no | 60 | no |  |
| `cmd_blueprint` | `/blueprint` | 122x40 | 76 | no | 76 | no |  |
| `cmd_curator` | `/curator` | 122x40 | 36 | no | 34 | no |  |
| `cmd_kanban` | `/kanban` | 122x40 | 56 | no | 54 | no |  |
| `cmd_browser` | `/browser` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_pet` | `/pet` | 122x40 | 6 | no | 2 | no |  |
| `cmd_egress` | `/egress` | 122x40 | 2 | no | 0 | yes |  |
| `cmd_debug` | `/debug` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_title` | `/title` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_compress_preview` | `/compress --preview` | 122x40 | 6 | no | 0 | yes |  |
| `cmd_rewind` | `/rewind` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_undo` | `/undo` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_retry` | `/retry` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_stop` | `/stop` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_bg` | `/bg` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_btw` | `/btw` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_steer` | `/steer` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_moa` | `/moa` | 122x40 | 8 | no | 2 | no |  |
| `cmd_plan` | `/plan` | 122x40 | 60 | no | 60 | no |  |
| `cmd_copy` | `/copy` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_image` | `/image` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_export` | `/export` | 122x40 | 20 | no | 16 | no |  |
| `cmd_import` | `/import` | 122x40 | 10 | no | 4 | no |  |
| `cmd_handoff` | `/handoff` | 122x40 | 60 | no | 60 | no |  |
| `cmd_resume` | `/resume` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_reload` | `/reload` | 122x40 | 6 | no | 2 | no |  |
| `cmd_reload_skills` | `/reload-skills` | 122x40 | 4 | no | 0 | yes |  |
| `startup_git_100x30` | (none, git-repo) | 100x30 | 6 | no | 0 | yes |  |
| `cmd_diff_closed` | `/diff` + Enter + Esc | 122x40 | 4 | no | 0 | yes |  |
| `cmd_cron_closed` | `/cron` + Enter + q | 122x40 | 4 | no | 0 | yes |  |
| `cmd_whoami_closed` | `/whoami` + Enter + Esc | 122x40 | 4 | no | 0 | yes |  |
| `cmd_focus_status` | `/focus status` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_busy_status` | `/busy status` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_timestamps_status` | `/timestamps status` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_fast_status` | `/fast status` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_approvals_status` | `/approvals status` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_indicator_status` | `/indicator status` | 122x40 | 4 | no | 0 | yes |  |
| `picker_model_closed` | `/model` + Enter + Esc | 122x40 | 4 | no | 0 | yes |  |
| `picker_sessions_closed` | `/sessions` + Enter + Esc | 122x40 | 4 | no | 0 | yes |  |
| `cmd_battery_status` | `/battery status` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_reasoning_status` | `/reasoning status` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_statusbar_status` | `/statusbar status` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_verbose_status` | `/verbose status` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_yolo_status` | `/yolo status` | 122x40 | 4 | no | 0 | yes |  |
| `cmd_autoprune_status` | `/autoprune status` | 122x40 | 10 | no | 4 | no |  |
| `cmd_queue_list` | `/queue list` | 122x40 | 6 | no | 0 | yes |  |
| `cmd_skin_status` | `/skin status` | 122x40 | 6 | no | 2 | no |  |

## Intended Differences

- `/worktree`: creates, lists, switches, and removes isolated git worktrees for the session (`surface/slash_commands_parity.go`); upstream shared gateway returns 'not available on the shared gateway yet'.
- `/snapshot`: saves, lists, and restores named workspace/session snapshots (`surface/slash_commands_extended.go`); upstream shared gateway returns 'not available on the shared gateway yet'.
- `/import`: imports an exported Hermes session JSON/Markdown transcript into the active session (`surface/journey_export_import.go`); upstream shared gateway returns 'not available on the shared gateway yet'.
- `/export`: exports the current session transcript to JSON or Markdown (`surface/journey_export_import.go`); upstream shared gateway returns 'not available on the shared gateway yet'.
- `/pet`: toggles and selects the Hermes Petdex companion in the status chrome (`surface/slash_commands_extended.go`); upstream shared gateway returns 'not available on the shared gateway yet'.
- `picker_tools` (`/tools`): groups and labels pig-hermes's own live tool catalogue using upstream's layout (`overlays_native.go`); differs only because the piglet's real tool catalogue differs from upstream's.
- `cmd_toolsets` (`/toolsets`): renders pig-hermes's own live toolsets in upstream's bordered pager (`surface.go:1559-1620`, `locales/en.yaml:3470-3474`); differs because pig-hermes does not ship upstream's desktop/Discord/Feishu/plugin toolsets. Layout parity with an equalised catalogue verified in `TestToolsetsPagerEqualisedCatalogueMatchesUpstreamLayout` (`frontend/overlays_native_test.go:161-196`).
- `cmd_blueprint` (`/blueprint`): honestly reports `/blueprint is not provided by pig-hermes.` (`slash_commands_parity.go`); upstream's 16 automation blueprints require gateway scheduled-job/calendar/inbox integrations not present in pig-hermes.
- `cmd_memory` (`/memory`): opens pig-hermes's bounded `MEMORY.md`/`USER.md` view in upstream's pager overlay (`surface.go:1151-1171`, `createSlashHandler.ts:159-163`); upstream's `/memory` triggers autocomplete for `/memory-graph` in TUI.
- `/trust`: PiG's built-in `/trust` command is restored (unstripped in `piglets/pig-hermes/piglet.yaml`) so users can trust projects without hand-editing `trust.json`; upstream Hermes has no `/trust` command.
- Untrusted project `.env` & context files (`AGENTS.md`, `.hermes.md`, `CLAUDE.md`, `.cursorrules`): Hermes loads a project `.env` (`env_loader.py:967`) and project context files (`prompt_builder.py:142-1670`) without a trust prompt; pig-hermes ignores repo `.env` and gates project context files + skills on explicit project trust (`memoryskills/project_trust.go`, `prompt.go:159`, `skills_tools.go:258`).

## Scripted Model Turns (Clean Synthetic HOME + Local OpenAI SSE Stub)

| Scenario | Diff Lines | Identical | Notes |
|---|---:|---|---|
| `full_turn_122x40` | 14 | no |  |
| `full_turn_100x30` | 4 | no |  |
| `full_turn_80x24` | 2 | no |  |
| `mid_turn_122x40_mid` | 10 | no |  |
| `mid_turn_122x40` | 12 | no |  |
| `approval_turn_122x40` | 8 | no |  |
| `clarify_turn_122x40` | 8 | no |  |
| `failing_cmd_122x40` | 8 | no |  |
| `long_output_122x40` | 14 | no |  |
| `multi_patch_122x40` | 26 | no |  |
| `interrupt_turn_122x40` | 12 | no |  |
| `second_turn_122x40` | 10 | no |  |
| `image_turn_122x40` | 18 | no | stub image part received: upstream=True, piglet=True |
| `approval_once_122x40` | 12 | no |  |
| `approval_session_122x40` | 12 | no |  |
| `approval_deny_122x40` | 14 | no |  |
| `approval_tell_122x40` | 14 | no |  |
| `approval_multi_tool_122x40` | 18 | no |  |
| `clarify_select_122x40` | 10 | no |  |
| `clarify_cancel_122x40` | 8 | no |  |

**Scripted Turns Total: 0 / 20 identical**

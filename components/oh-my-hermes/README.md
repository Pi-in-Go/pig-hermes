# oh-my-hermes Component

Fused Go PiG extension porting the core orchestration, category model routing, DAG + team lanes (`omh_dag`), status/HUD (`omh_status`), evidence-boundary ledger, unified `omh_todo`, `OmhMemoryProvider`, v7 Places/Handover slash commands, `main_session`/`card_contract`/`card_review`/`delegation.backend` settings, themes, and CLI subcommands of `rlaope/oh-my-hermes` (`v7.0.3`, `b5405a729c652b66f3723989d912e53bb470446a`).

Built directly on `components/pig-hermes-core` seams (`delegation.RegisterRouteResolver`, `memory.RegisterGlobalProvider`, `todo.Default()`, `usage.Default()`, `events.Channel*`, `cli.RegisterSubcommand`, and `sdk.SystemPromptSections.Set("omh_*", ...)`) with zero code duplication from `pig-hermes`.

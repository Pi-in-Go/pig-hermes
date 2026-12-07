package surface

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/MichaelKinsy/PiG/extensions/sdk/clihook"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/safety"
)

// runHooksSubcommand implements `hermes hooks {list|test|revoke|doctor}` matching
// upstream hermes_cli/hooks.py.
func runHooksSubcommand(env clihook.Env, args []string) int {
	out := envOut(env)
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(out, "Usage: hermes hooks {list|test|revoke|doctor}")
		fmt.Fprintln(out, "  list              Show configured shell hooks and allowlist status")
		fmt.Fprintln(out, "  test <event>      Fire configured hooks for <event> with a synthetic payload [--for-tool <name>] [--payload-file <path>]")
		fmt.Fprintln(out, "  revoke <command>  Remove allowlist entries for <command>")
		fmt.Fprintln(out, "  doctor            Validate script permissions, allowlist, mtime drift, and JSON output")
		return 0
	}

	p := paths.ResolveProfilePaths("")
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	rest := args[1:]

	switch sub {
	case "list", "ls":
		return runHooksList(out, p)
	case "test":
		return runHooksTest(out, p, rest)
	case "revoke", "remove", "rm":
		return runHooksRevoke(out, p, rest)
	case "doctor":
		return runHooksDoctor(out, p)
	default:
		fmt.Fprintf(out, "Unknown hooks subcommand: %s\n", sub)
		fmt.Fprintln(out, "Usage: hermes hooks {list|test|revoke|doctor}")
		return 2
	}
}

func loadConfiguredShellHooks(p paths.ProfilePaths) safety.ShellHookParseResult {
	hooksMap := safety.ParseHooksYAMLFromConfigFile(p.ConfigFile)
	return safety.ParseShellHooks(hooksMap)
}

func findShellHookApproval(al safety.ShellHookAllowlist, event, command string) *safety.ShellHookApproval {
	for i := range al.Approvals {
		if al.Approvals[i].Event == event && al.Approvals[i].Command == command {
			return &al.Approvals[i]
		}
	}
	return nil
}

func runHooksList(out interface{ Write([]byte) (int, error) }, p paths.ProfilePaths) int {
	parsed := loadConfiguredShellHooks(p)
	for _, w := range parsed.Warnings {
		fmt.Fprintf(out, "warning: %s\n", w)
	}
	if len(parsed.Specs) == 0 {
		fmt.Fprintln(out, "No shell hooks configured in ~/.hermes/config.yaml.")
		return 0
	}
	al, _ := safety.LoadShellHookAllowlist(p.Home)
	byEvent := make(map[string][]safety.ShellHookSpec)
	for _, sp := range parsed.Specs {
		byEvent[sp.Event] = append(byEvent[sp.Event], sp)
	}
	events := make([]string, 0, len(byEvent))
	for ev := range byEvent {
		events = append(events, ev)
	}
	sort.Strings(events)

	fmt.Fprintf(out, "Configured shell hooks (%d total):\n\n", len(parsed.Specs))
	for _, ev := range events {
		fmt.Fprintf(out, "  [%s]\n", ev)
		for _, sp := range byEvent[ev] {
			entry := findShellHookApproval(al, sp.Event, sp.Command)
			status := "✗ not allowlisted"
			if entry != nil {
				status = "✓ allowed"
			}
			matcherPart := ""
			if sp.Matcher != "" {
				matcherPart = fmt.Sprintf(" matcher=%q", sp.Matcher)
			}
			fmt.Fprintf(out, "    - %s%s (timeout=%ds, %s)\n", sp.Command, matcherPart, sp.TimeoutSec, status)
			if entry != nil && entry.ApprovedAt != "" {
				fmt.Fprintf(out, "      approved_at: %s\n", entry.ApprovedAt)
				if entry.ScriptMtimeAtApproval != "" {
					nowMtime := safety.ScriptMtimeISO(sp.Command)
					if nowMtime != "" && nowMtime > entry.ScriptMtimeAtApproval {
						fmt.Fprintf(out, "      ⚠ script modified since approval (was %s, now %s) — run `hermes hooks doctor` to re-validate\n",
							entry.ScriptMtimeAtApproval, nowMtime)
					}
				}
			}
		}
		fmt.Fprintln(out)
	}
	return 0
}

func runHooksTest(out interface{ Write([]byte) (int, error) }, p paths.ProfilePaths, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(out, "Usage: hermes hooks test <event> [--for-tool <name>] [--payload-file <path>]")
		return 2
	}
	event := strings.TrimSpace(args[0])
	if !safety.ValidShellHooks[event] {
		fmt.Fprintf(out, "Unknown event: %q\n", event)
		return 2
	}
	forTool := ""
	payloadFile := ""
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--for-tool":
			if i+1 < len(args) {
				i++
				forTool = args[i]
			}
		case "--payload-file":
			if i+1 < len(args) {
				i++
				payloadFile = args[i]
			}
		default:
			if strings.HasPrefix(args[i], "--for-tool=") {
				forTool = strings.TrimPrefix(args[i], "--for-tool=")
			} else if strings.HasPrefix(args[i], "--payload-file=") {
				payloadFile = strings.TrimPrefix(args[i], "--payload-file=")
			}
		}
	}

	toolName := forTool
	toolInput := map[string]any{}
	if event == "pre_tool_call" || event == "post_tool_call" {
		if toolName == "" {
			toolName = "terminal"
		}
		toolInput["command"] = "echo hello"
	}
	if payloadFile != "" {
		raw, err := os.ReadFile(payloadFile)
		if err != nil {
			fmt.Fprintf(out, "Error reading payload file: %v\n", err)
			return 1
		}
		var custom map[string]any
		if err := json.Unmarshal(raw, &custom); err == nil {
			if tn, ok := custom["tool_name"].(string); ok && tn != "" {
				toolName = tn
			}
			if ti, ok := custom["args"].(map[string]any); ok {
				toolInput = ti
			}
		}
	}

	parsed := loadConfiguredShellHooks(p)
	var specs []safety.ShellHookSpec
	for _, sp := range parsed.Specs {
		if sp.Event != event {
			continue
		}
		if forTool != "" && safety.ShellToolEvents[sp.Event] && !sp.MatchesTool(forTool) {
			continue
		}
		specs = append(specs, sp)
	}
	if len(specs) == 0 {
		fmt.Fprintf(out, "No shell hooks configured for event: %s\n", event)
		return 0
	}

	cwd, _ := os.Getwd()
	fmt.Fprintf(out, "Firing %d hook(s) for event '%s':\n\n", len(specs), event)
	for _, sp := range specs {
		fmt.Fprintf(out, "  → %s\n", sp.Command)
		res, directive, err := safety.RunShellHookOnce(context.Background(), sp, toolName, toolInput, "test-session", cwd, p.ProfileName)
		if err != nil {
			fmt.Fprintf(out, "      ✗ error: %v\n\n", err)
			continue
		}
		if res.Error != "" {
			fmt.Fprintf(out, "      ✗ error: %s\n", res.Error)
		} else if res.TimedOut {
			fmt.Fprintf(out, "      ✗ timed out after %.2fs\n", res.ElapsedSeconds)
		} else {
			fmt.Fprintf(out, "      exit=%d  elapsed=%.3fs\n", res.ReturnCode, res.ElapsedSeconds)
			if s := strings.TrimSpace(res.Stdout); s != "" {
				fmt.Fprintf(out, "      stdout: %s\n", truncateStr(s, 400))
			}
			if s := strings.TrimSpace(res.Stderr); s != "" {
				fmt.Fprintf(out, "      stderr: %s\n", truncateStr(s, 400))
			}
		}
		if len(directive) > 0 {
			b, _ := json.Marshal(directive)
			fmt.Fprintf(out, "      parsed (Hermes wire shape): %s\n", string(b))
		} else {
			fmt.Fprintln(out, "      parsed: <none — hook contributed nothing to the dispatcher>")
		}
		fmt.Fprintln(out)
	}
	return 0
}

func runHooksRevoke(out interface{ Write([]byte) (int, error) }, p paths.ProfilePaths, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(out, "Usage: hermes hooks revoke <command>")
		return 2
	}
	cmd := strings.Join(args, " ")
	before, readable := safety.LoadShellHookAllowlist(p.Home)
	if !readable {
		fmt.Fprintln(out, "Error: shell hook allowlist is unreadable")
		return 1
	}
	if err := safety.RevokeShellHook(p.Home, "", cmd); err != nil {
		fmt.Fprintf(out, "Error revoking shell hook: %v\n", err)
		return 1
	}
	after, _ := safety.LoadShellHookAllowlist(p.Home)
	removed := len(before.Approvals) - len(after.Approvals)
	if removed <= 0 {
		fmt.Fprintf(out, "No allowlist entry found for command: %s\n", cmd)
		return 0
	}
	fmt.Fprintf(out, "Removed %d allowlist entry/entries for: %s\n", removed, cmd)
	return 0
}

func runHooksDoctor(out interface{ Write([]byte) (int, error) }, p paths.ProfilePaths) int {
	parsed := loadConfiguredShellHooks(p)
	if len(parsed.Specs) == 0 {
		fmt.Fprintln(out, "No shell hooks configured — nothing to check.")
		return 0
	}
	al, _ := safety.LoadShellHookAllowlist(p.Home)
	cwd, _ := os.Getwd()
	fmt.Fprintf(out, "Checking %d configured shell hook(s)...\n\n", len(parsed.Specs))
	problems := 0
	for _, sp := range parsed.Specs {
		fmt.Fprintf(out, "  [%s] %s\n", sp.Event, sp.Command)
		execOK, execReason := safety.ScriptIsExecutable(sp.Command)
		if execOK {
			fmt.Fprintln(out, "      ✓ script exists and is executable")
		} else {
			problems++
			fmt.Fprintf(out, "      ✗ script missing or not executable (%s)\n", execReason)
		}
		entry := findShellHookApproval(al, sp.Event, sp.Command)
		if entry != nil {
			fmt.Fprintf(out, "      ✓ allowlisted (approved %s)\n", nonEmptyOr(entry.ApprovedAt, "?"))
			if entry.ScriptMtimeAtApproval != "" {
				nowMtime := safety.ScriptMtimeISO(sp.Command)
				if nowMtime != "" && nowMtime > entry.ScriptMtimeAtApproval {
					problems++
					fmt.Fprintf(out, "      ⚠ script modified since approval (was %s, now %s) — review changes, then `hermes hooks revoke` + re-approve\n",
						entry.ScriptMtimeAtApproval, nowMtime)
				} else if nowMtime == entry.ScriptMtimeAtApproval {
					fmt.Fprintln(out, "      ✓ script unchanged since approval")
				}
			}
		} else {
			problems++
			fmt.Fprintln(out, "      ✗ not allowlisted — hook will NOT fire at runtime (confirm at TTY prompt or set HERMES_ACCEPT_HOOKS=1)")
		}
		if entry == nil {
			fmt.Fprintln(out, "      ℹ skipped JSON smoke test — not allowlisted yet.")
		} else if execOK {
			res, _, _ := safety.RunShellHookOnce(context.Background(), sp, "terminal", map[string]any{"command": "echo hello"}, "doctor-session", cwd, p.ProfileName)
			if res.TimedOut {
				problems++
				fmt.Fprintf(out, "      ✗ timed out after %.2fs on synthetic payload\n", res.ElapsedSeconds)
			} else if res.Error != "" {
				problems++
				fmt.Fprintf(out, "      ✗ execution error: %s\n", res.Error)
			} else {
				trimmed := strings.TrimSpace(res.Stdout)
				if trimmed == "" {
					fmt.Fprintf(out, "      ✓ ran clean with empty stdout (exit=%d, %.3fs) — hook is observer-only\n", res.ReturnCode, res.ElapsedSeconds)
				} else {
					var js any
					if json.Unmarshal([]byte(trimmed), &js) == nil {
						fmt.Fprintf(out, "      ✓ produced valid JSON on synthetic payload (exit=%d, %.3fs)\n", res.ReturnCode, res.ElapsedSeconds)
					} else {
						problems++
						fmt.Fprintf(out, "      ✗ stdout was not valid JSON (exit=%d, %.3fs): %s\n", res.ReturnCode, res.ElapsedSeconds, truncateStr(trimmed, 120))
					}
				}
			}
		}
		fmt.Fprintln(out)
	}
	if problems > 0 {
		fmt.Fprintf(out, "%d issue(s) found. Fix before relying on these hooks.\n", problems)
		return 1
	}
	fmt.Fprintln(out, "All shell hooks look healthy.")
	return 0
}

func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 3 {
		return s[:max]
	}
	return s[:max-3] + "..."
}

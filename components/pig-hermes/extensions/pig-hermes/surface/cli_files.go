package surface

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/Pi-in-Go/PiG/extensions/sdk/clihook"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/checkpoints"
)

func runFilesSubcommand(env clihook.Env, args []string) int {
	out := envOut(env)
	errOut := envErr(env)
	action := "versions"
	var rest []string
	if len(args) > 0 {
		switch strings.ToLower(args[0]) {
		case "versions", "history", "list":
			action = "versions"
			rest = args[1:]
		case "restore", "revert":
			action = "restore"
			rest = args[1:]
		default:
			rest = args
		}
	}
	asJSON := false
	filtered := rest[:0]
	for _, arg := range rest {
		if arg == "--json" {
			asJSON = true
			continue
		}
		filtered = append(filtered, arg)
	}
	rest = filtered
	if len(rest) < 1 {
		fmt.Fprintln(errOut, "usage: hermes files versions <path> | hermes files restore <path> <hash|#>")
		return 2
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(errOut, "error: resolve cwd: %v\n", err)
		return 1
	}
	mgr := checkpoints.Default()
	if mgr == nil {
		fmt.Fprintln(errOut, "error: checkpoint manager unavailable")
		return 1
	}
	path := rest[0]
	switch action {
	case "versions":
		versions, err := mgr.FileVersions(cwd, path)
		if err != nil {
			fmt.Fprintf(errOut, "error: %v\n", err)
			return 1
		}
		if asJSON {
			writeCLIApprovalsJSON(env, map[string]any{"ok": true, "path": path, "versions": versions, "count": len(versions)})
			return 0
		}
		if len(versions) == 0 {
			fmt.Fprintf(out, "No retained versions for %s.\n", path)
			return 0
		}
		fmt.Fprintf(out, "Retained versions for %s (%d):\n", path, len(versions))
		fmt.Fprintf(out, "  %-3s %-12s %-24s %8s  %s\n", "#", "HASH", "TIMESTAMP", "SIZE", "REASON")
		for i, v := range versions {
			fmt.Fprintf(out, "  %-3d %-12s %-24s %8d  %s\n", i+1, v.ShortHash, v.Timestamp, v.Size, v.Reason)
		}
		return 0
	case "restore":
		if len(rest) < 2 {
			fmt.Fprintln(errOut, "usage: hermes files restore <path> <hash|#>")
			return 2
		}
		ref := rest[1]
		if idx, convErr := strconv.Atoi(ref); convErr == nil && idx >= 1 {
			versions, verr := mgr.FileVersions(cwd, path)
			if verr != nil {
				fmt.Fprintf(errOut, "error: %v\n", verr)
				return 1
			}
			if idx > len(versions) {
				fmt.Fprintf(errOut, "error: version #%d out of range (have %d)\n", idx, len(versions))
				return 1
			}
			ref = versions[idx-1].Hash
		}
		res := mgr.RestoreFileVersion(cwd, path, ref)
		if asJSON {
			writeCLIApprovalsJSON(env, res)
			if !res.Success {
				return 1
			}
			return 0
		}
		if !res.Success {
			fmt.Fprintf(errOut, "error: %s\n", res.Error)
			return 1
		}
		fmt.Fprintf(out, "Restored %s to version %s (pre-restore safety checkpoint %s)\n", res.Path, res.RestoredTo, res.PreRestoreHash)
		return 0
	default:
		fmt.Fprintln(errOut, "usage: hermes files [versions <path> | restore <path> <hash|#>]")
		return 2
	}
}

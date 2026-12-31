package surface

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Pi-in-Go/PiG/extensions/sdk/clihook"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
)

// SavedMachine is one saved SSH machine in the shared gateway-connections
// registry (<hermes home>/gateway-connections.json).
type SavedMachine struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Kind        string `json:"kind"`
	Host        string `json:"host,omitempty"`
	User        string `json:"user,omitempty"`
	Port        int    `json:"port,omitempty"`
	AgentAccess bool   `json:"agent_access"`
	CreatedAt   string `json:"created_at"`
}

type machinesRegistryFile struct {
	Version     int            `json:"version"`
	Connections []SavedMachine `json:"connections"`
}

func machinesRegistryPath(p paths.ProfilePaths) string {
	root := strings.TrimSpace(p.RootHome)
	if root == "" {
		root = strings.TrimSpace(p.Home)
	}
	if root == "" {
		root = paths.ResolveProfilePaths("").RootHome
	}
	return filepath.Join(root, "gateway-connections.json")
}

func loadMachinesRegistry(p paths.ProfilePaths) (machinesRegistryFile, error) {
	doc := machinesRegistryFile{Version: 1}
	raw, err := os.ReadFile(machinesRegistryPath(p))
	if err != nil {
		if os.IsNotExist(err) {
			return doc, nil
		}
		return doc, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return doc, nil
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return doc, fmt.Errorf("parse gateway-connections.json: %w", err)
	}
	if doc.Version == 0 {
		doc.Version = 1
	}
	return doc, nil
}

func saveMachinesRegistry(p paths.ProfilePaths, doc machinesRegistryFile) error {
	doc.Version = 1
	sort.Slice(doc.Connections, func(i, j int) bool { return doc.Connections[i].ID < doc.Connections[j].ID })
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	path := machinesRegistryPath(p)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".machines-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

func machineLabelKey(s string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

func parseMachineTarget(raw string, explicitPort int) (host, user string, port int, err error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", "", 0, fmt.Errorf("SSH target is required (e.g. ssh://user@host or user@host)")
	}
	if explicitPort != 0 && (explicitPort < 1 || explicitPort > 65535) {
		return "", "", 0, fmt.Errorf("unsafe SSH port %d (must be 1-65535)", explicitPort)
	}
	if strings.Contains(text, "://") {
		u, parseErr := url.Parse(text)
		if parseErr != nil {
			return "", "", 0, fmt.Errorf("invalid SSH target: %v", parseErr)
		}
		if !strings.EqualFold(u.Scheme, "ssh") {
			return "", "", 0, fmt.Errorf("expected an ssh:// target, got %s://", u.Scheme)
		}
		if u.User != nil {
			if _, hasPass := u.User.Password(); hasPass {
				return "", "", 0, fmt.Errorf("do not put a password in an ssh:// target; use SSH keys or ssh-agent")
			}
			user = u.User.Username()
		}
		if u.Path != "" && u.Path != "/" {
			return "", "", 0, fmt.Errorf("SSH target must not include a path")
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return "", "", 0, fmt.Errorf("SSH target must not include a query or fragment")
		}
		host = u.Hostname()
		if p := u.Port(); p != "" {
			n, convErr := strconv.Atoi(p)
			if convErr != nil || n < 1 || n > 65535 {
				return "", "", 0, fmt.Errorf("invalid SSH port %q", p)
			}
			port = n
		}
	} else {
		cleaned := text
		if strings.HasPrefix(strings.ToLower(cleaned), "ssh ") {
			cleaned = strings.TrimSpace(cleaned[4:])
		}
		if at := strings.LastIndex(cleaned, "@"); at >= 0 {
			user = cleaned[:at]
			cleaned = cleaned[at+1:]
		}
		if strings.HasPrefix(cleaned, "[") {
			if end := strings.Index(cleaned, "]"); end > 0 {
				host = cleaned[1:end]
				rest := cleaned[end+1:]
				if strings.HasPrefix(rest, ":") {
					n, convErr := strconv.Atoi(strings.TrimPrefix(rest, ":"))
					if convErr != nil || n < 1 || n > 65535 {
						return "", "", 0, fmt.Errorf("invalid SSH port %q", strings.TrimPrefix(rest, ":"))
					}
					port = n
				}
			}
		} else if strings.Count(cleaned, ":") == 1 {
			hostPart, portPart, _ := strings.Cut(cleaned, ":")
			host = hostPart
			n, convErr := strconv.Atoi(portPart)
			if convErr != nil || n < 1 || n > 65535 {
				return "", "", 0, fmt.Errorf("invalid SSH port %q", portPart)
			}
			port = n
		} else {
			host = cleaned
		}
	}
	if explicitPort != 0 {
		port = explicitPort
	}
	if port == 0 {
		port = 22
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return "", "", 0, fmt.Errorf("SSH target needs a host")
	}
	if strings.ContainsAny(host, " \t\r\n/") {
		return "", "", 0, fmt.Errorf("invalid SSH host %q", host)
	}
	return host, strings.TrimSpace(user), port, nil
}

func findSavedMachine(doc *machinesRegistryFile, needle string) int {
	needle = strings.TrimSpace(needle)
	if needle == "" {
		return -1
	}
	for i := range doc.Connections {
		if doc.Connections[i].ID == needle {
			return i
		}
	}
	key := machineLabelKey(needle)
	for i := range doc.Connections {
		if machineLabelKey(doc.Connections[i].Label) == key || machineLabelKey(doc.Connections[i].ID) == key {
			return i
		}
	}
	return -1
}

func formatMachineTarget(m SavedMachine) string {
	host := m.Host
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	target := host
	if m.Port != 22 && m.Port != 0 {
		target += fmt.Sprintf(":%d", m.Port)
	}
	if m.User != "" {
		target = m.User + "@" + target
	}
	return "ssh://" + target
}

func runMachinesSubcommand(env clihook.Env, args []string) int {
	out := envOut(env)
	errOut := envErr(env)
	p := paths.ResolveProfilePaths("")
	doc, err := loadMachinesRegistry(p)
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	action := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = strings.ToLower(strings.TrimSpace(args[0]))
		args = args[1:]
	}
	switch action {
	case "list", "ls":
		if len(doc.Connections) == 0 {
			fmt.Fprintln(out, "No saved machines. Add one with: hermes machines add <name> <user@host>")
			return 0
		}
		fmt.Fprintf(out, "Saved machines (%s)\n", machinesRegistryPath(p))
		fmt.Fprintf(out, "%-16s %-20s %-28s %s\n", "ID", "LABEL", "TARGET", "AGENT")
		for _, m := range doc.Connections {
			access := "off"
			if m.AgentAccess {
				access = "on"
			}
			fmt.Fprintf(out, "%-16s %-20s %-28s %s\n", m.ID, m.Label, formatMachineTarget(m), access)
		}
		return 0

	case "add":
		var name, target, label string
		explicitPort := 0
		noAgent := false
		var positional []string
		for i := 0; i < len(args); i++ {
			arg := args[i]
			switch {
			case arg == "--no-agent":
				noAgent = true
			case arg == "--agent":
				noAgent = false
			case arg == "--port" && i+1 < len(args):
				i++
				n, err := strconv.Atoi(args[i])
				if err != nil {
					fmt.Fprintf(errOut, "error: --port must be a number\n")
					return 2
				}
				explicitPort = n
			case strings.HasPrefix(arg, "--port="):
				n, err := strconv.Atoi(strings.TrimPrefix(arg, "--port="))
				if err != nil {
					fmt.Fprintf(errOut, "error: --port must be a number\n")
					return 2
				}
				explicitPort = n
			case arg == "--label" && i+1 < len(args):
				i++
				label = strings.TrimSpace(args[i])
			case strings.HasPrefix(arg, "--label="):
				label = strings.TrimSpace(strings.TrimPrefix(arg, "--label="))
			case strings.HasPrefix(arg, "-"):
				fmt.Fprintf(errOut, "error: unknown machines flag %q\n", arg)
				return 2
			default:
				positional = append(positional, arg)
			}
		}
		if len(positional) < 2 {
			fmt.Fprintln(errOut, "usage: hermes machines add <name> <[user@]host[:port]|ssh://[user@]host[:port]> [--port N] [--no-agent] [--label LABEL]")
			return 2
		}
		name = strings.TrimSpace(positional[0])
		target = strings.TrimSpace(positional[1])
		id := machineLabelKey(name)
		if id == "" {
			fmt.Fprintf(errOut, "error: invalid machine name %q\n", name)
			return 2
		}
		if findSavedMachine(&doc, id) >= 0 {
			fmt.Fprintf(errOut, "error: a machine named %q is already saved\n", name)
			return 1
		}
		host, user, port, err := parseMachineTarget(target, explicitPort)
		if err != nil {
			fmt.Fprintf(errOut, "error: %v\n", err)
			return 2
		}
		if label == "" {
			label = name
		}
		rec := SavedMachine{
			ID:          id,
			Label:       label,
			Kind:        "ssh",
			Host:        host,
			User:        user,
			Port:        port,
			AgentAccess: !noAgent,
			CreatedAt:   time.Now().UTC().Format(time.RFC3339),
		}
		doc.Connections = append(doc.Connections, rec)
		if err := saveMachinesRegistry(p, doc); err != nil {
			fmt.Fprintf(errOut, "error: %v\n", err)
			return 1
		}
		access := "agent access on"
		if noAgent {
			access = "agent access off (use `hermes machines allow " + rec.ID + "` to enable)"
		}
		fmt.Fprintf(out, "Saved machine %s -> %s (%s)\n", rec.ID, formatMachineTarget(rec), access)
		return 0

	case "show", "status":
		if len(args) < 1 {
			return runMachinesSubcommand(env, []string{"list"})
		}
		idx := findSavedMachine(&doc, args[0])
		if idx < 0 {
			fmt.Fprintf(errOut, "error: no saved machine matching %q\n", args[0])
			return 1
		}
		m := doc.Connections[idx]
		access := "off"
		if m.AgentAccess {
			access = "on"
		}
		fmt.Fprintf(out, "Machine %s\n  label:        %s\n  target:       %s\n  agent access: %s\n  created:      %s\n",
			m.ID, m.Label, formatMachineTarget(m), access, m.CreatedAt)
		return 0

	case "remove", "rm", "delete":
		if len(args) < 1 {
			fmt.Fprintln(errOut, "usage: hermes machines remove <name>")
			return 2
		}
		idx := findSavedMachine(&doc, args[0])
		if idx < 0 {
			fmt.Fprintf(errOut, "error: no saved machine matching %q\n", args[0])
			return 1
		}
		removed := doc.Connections[idx]
		doc.Connections = append(doc.Connections[:idx], doc.Connections[idx+1:]...)
		if err := saveMachinesRegistry(p, doc); err != nil {
			fmt.Fprintf(errOut, "error: %v\n", err)
			return 1
		}
		fmt.Fprintf(out, "Removed machine %s (%s)\n", removed.ID, formatMachineTarget(removed))
		return 0

	case "allow", "deny":
		if len(args) < 1 {
			fmt.Fprintf(errOut, "usage: hermes machines %s <name>\n", action)
			return 2
		}
		idx := findSavedMachine(&doc, args[0])
		if idx < 0 {
			fmt.Fprintf(errOut, "error: no saved machine matching %q\n", args[0])
			return 1
		}
		doc.Connections[idx].AgentAccess = action == "allow"
		if err := saveMachinesRegistry(p, doc); err != nil {
			fmt.Fprintf(errOut, "error: %v\n", err)
			return 1
		}
		state := "on"
		if action == "deny" {
			state = "off"
		}
		fmt.Fprintf(out, "Agent access for %s is now %s\n", doc.Connections[idx].ID, state)
		return 0

	default:
		fmt.Fprintln(errOut, "usage: hermes machines [list|add <name> <target>|show <name>|remove <name>|allow <name>|deny <name>]")
		return 2
	}
}

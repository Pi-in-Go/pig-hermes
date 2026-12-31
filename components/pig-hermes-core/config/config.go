// Package config parses and writes Hermes config.yaml and .env files using pure Go stdlib.
// Matches hermes_cli/config_defaults.py and hermes_cli/config_env_routing.py.
package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
)

// UpstreamVersion and UpstreamCommit record the pinned NousResearch/hermes-agent
// release tag and full 40-character commit SHA.
const (
	UpstreamVersion = "v1.1.2"
	UpstreamCommit  = "3f7925dc868bae511b908c5bcdf18eee4ba114e9"
)

// RemovedMemoryProviders lists memory providers removed in Hermes Agent v0.23.6.
var RemovedMemoryProviders = map[string]string{
	"byterover": "v0.23.6",
	"retaindb":  "v0.23.6",
}

// PluginMovedPlatforms lists messaging platforms moved from core to plugins in Hermes Agent v0.23.6.
var PluginMovedPlatforms = map[string]string{
	"feishu":   "Feishu / Lark (installed by default as a plugin, idle until configured)",
	"lark":     "Feishu / Lark (installed by default as a plugin, idle until configured)",
	"qq":       "QQ Bot (now runs as a plugin instead of in core)",
	"dingtalk": "DingTalk (now runs as a plugin instead of in core)",
	"weixin":   "Weixin (now runs as a plugin instead of in core)",
}

// DeprecationWarning describes a configuration key or value affected by an upstream change.
type DeprecationWarning struct {
	Key     string
	Value   string
	Message string
}

// CheckDeprecations inspects loaded config keys and values for providers removed
// or platforms moved to plugins in Hermes Agent v0.23.6.
func (c *Config) CheckDeprecations() []DeprecationWarning {
	if c == nil || len(c.Raw) == 0 {
		return nil
	}
	var warnings []DeprecationWarning
	seen := make(map[string]bool)
	add := func(key, val, msg string) {
		id := key + "|" + val
		if seen[id] {
			return
		}
		seen[id] = true
		warnings = append(warnings, DeprecationWarning{
			Key:     key,
			Value:   val,
			Message: msg,
		})
	}

	// Check removed memory providers (ByteRover, RetainDB) configured via memory.provider
	// or dedicated provider blocks.
	for _, key := range []string{"memory.provider", "memory_provider"} {
		val := strings.ToLower(strings.TrimSpace(c.Raw[key]))
		if ver, removed := RemovedMemoryProviders[val]; removed {
			add(key, val, fmt.Sprintf("memory provider %q was removed in Hermes Agent %s; remove %s from config.yaml or switch to the built-in memory store", val, ver, key))
		}
	}
	for k := range c.Raw {
		lk := strings.ToLower(k)
		for prov, ver := range RemovedMemoryProviders {
			if lk == "memory."+prov || strings.HasPrefix(lk, "memory."+prov+".") ||
				lk == prov || strings.HasPrefix(lk, prov+".") {
				add(k, prov, fmt.Sprintf("memory provider %q (config key %q) was removed in Hermes Agent %s; remove it from config.yaml", prov, k, ver))
			}
		}
	}

	// Check messaging platforms moved from core to plugins in v0.23.6.
	for k := range c.Raw {
		lk := strings.ToLower(k)
		for plat, note := range PluginMovedPlatforms {
			if lk == "platforms."+plat || strings.HasPrefix(lk, "platforms."+plat+".") ||
				lk == "gateway."+plat || strings.HasPrefix(lk, "gateway."+plat+".") ||
				lk == "messaging."+plat || strings.HasPrefix(lk, "messaging."+plat+".") ||
				lk == plat || strings.HasPrefix(lk, plat+".") {
				add("plugin:"+plat, plat, fmt.Sprintf("platform %q moved from core to a plugin in Hermes Agent v0.23.6: %s", plat, note))
			}
		}
	}

	sort.Slice(warnings, func(i, j int) bool {
		if warnings[i].Key != warnings[j].Key {
			return warnings[i].Key < warnings[j].Key
		}
		return warnings[i].Value < warnings[j].Value
	})
	return warnings
}

// Config holds the core Hermes configuration keys used by pig-hermes and derived Piglets.
type Config struct {
	Model                   string
	Provider                string
	BaseURL                 string
	Skin                    string
	Toolset                 string
	DisabledTools           []string
	MemoryLimit             int
	UserLimit               int
	MaxReadChars            int
	MaxOutputBytes          int
	MaxOutputLines          int
	MaxLineLength           int
	MaxSpawnDepth           int
	MaxConcurrent           int
	Yolo                    bool
	yoloFlag                atomic.Bool
	ApprovalMode            string            // "manual" (default), "smart", "off"
	ApprovalTimeoutSec      int               // default 300
	ApprovalDeny            []string          // approvals.deny unconditional fnmatch globs
	ApprovalSmartPolicy     string            // approvals.smart_policy
	ApprovalDenialBreaker   int               // approvals.denial_breaker_threshold (default 3)
	ApprovalCronMode        string            // "deny" (default) or "approve"
	ApprovalSingleQueryMode string            // "deny" (default) or "approve"
	ApprovalUnattendedMode  string            // "deny" (default) or "approve"
	ApprovalTools           map[string]string // approvals.tools rules: tool[/arg=glob] -> allow|ask|deny
	MemoryReviewChanges     bool              // memory.review_changes: queue memory batches for review
	RedactSecrets           *bool             // security.redact_secrets (nil = default true)
	RedactPhoneNumbers      *bool             // security.redact_phone_numbers (nil = default true)
	TerminalEnvPassthrough  []string          // terminal.env_passthrough allowlist (non-blocklisted vars only)
	Raw                     map[string]string
	MCPServers              map[string]MCPServerConfig
}

// NormalizeApprovalMode normalizes approvals.mode values including YAML 1.1 bools
// (where bare `off` parses as false). Unknown values default to "manual".
func NormalizeApprovalMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "off", "false", "no":
		return "off"
	case "smart":
		return "smart"
	default:
		return "manual"
	}
}

// NormalizeBinaryApprovalMode normalizes cron_mode / single_query_mode / unattended_mode
// to "approve" or "deny" (default "deny").
func NormalizeBinaryApprovalMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "approve", "off", "allow", "yes":
		return "approve"
	default:
		return "deny"
	}
}

// EffectiveApprovalMode returns "manual", "smart", or "off".
func (c *Config) EffectiveApprovalMode() string {
	if c == nil || c.ApprovalMode == "" {
		return "manual"
	}
	return NormalizeApprovalMode(c.ApprovalMode)
}

// EffectiveApprovalTimeout returns approvals.timeout in seconds (default 300, clamped to 1..31536000).
func (c *Config) EffectiveApprovalTimeout() int {
	const (
		defaultTimeout = 300
		maxSafeTimeout = 365 * 24 * 3600
	)
	if c == nil || c.ApprovalTimeoutSec <= 0 {
		return defaultTimeout
	}
	if c.ApprovalTimeoutSec > maxSafeTimeout {
		return maxSafeTimeout
	}
	return c.ApprovalTimeoutSec
}

// EffectiveDenialBreakerThreshold returns approvals.denial_breaker_threshold (default 3).
func (c *Config) EffectiveDenialBreakerThreshold() int {
	if c == nil || c.ApprovalDenialBreaker <= 0 {
		return 3
	}
	return c.ApprovalDenialBreaker
}

// IsYolo returns the live approval-bypass state (thread-safe).
func (c *Config) IsYolo() bool {
	if c == nil {
		return false
	}
	return c.yoloFlag.Load() || c.Yolo
}

// SetYolo updates the live approval-bypass state (thread-safe).
func (c *Config) SetYolo(v bool) {
	if c == nil {
		return
	}
	c.Yolo = v
	c.yoloFlag.Store(v)
}

// Getenv returns os.Getenv(key), falling back to values loaded from ~/.hermes/.env.
func (c *Config) Getenv(key string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	if c != nil && c.Raw != nil {
		return c.Raw["env."+key]
	}
	return ""
}

// MCPServerConfig represents an entry under mcp_servers in ~/.hermes/config.yaml.
type MCPServerConfig struct {
	Name    string
	Command string
	Args    []string
	URL     string
	Env     map[string]string
	Headers map[string]string
	Enabled bool
}

// Default returns Hermes's documented defaults.
func Default() *Config {
	return &Config{
		Skin:           "default",
		Toolset:        "hermes-cli",
		MemoryLimit:    2200,
		UserLimit:      1375,
		MaxReadChars:   100000,
		MaxOutputBytes: 50000,
		MaxOutputLines: 2000,
		MaxLineLength:  2000,
		MaxSpawnDepth:  1,
		MaxConcurrent:  10,
		Raw:            make(map[string]string),
		MCPServers:     make(map[string]MCPServerConfig),
		ApprovalTools:  make(map[string]string),
	}
}

// Load reads config.yaml and .env from the given paths (missing files are not errors).
func Load(configFile, envFile string) (*Config, error) {
	cfg := Default()
	if data, err := os.ReadFile(configFile); err == nil {
		parseSimpleYAML(string(data), cfg)
	} else if !os.IsNotExist(err) {
		return cfg, err
	}
	if data, err := os.ReadFile(envFile); err == nil {
		envMap := ParseDotEnv(string(data))
		for k, v := range envMap {
			if _, exists := os.LookupEnv(k); !exists {
				cfg.Raw["env."+k] = v
			}
		}
	} else if !os.IsNotExist(err) {
		return cfg, err
	}
	expandConfigEnvVars(cfg)
	applyEnvOverrides(cfg)
	return cfg, nil
}

func applyEnvOverrides(cfg *Config) {
	if v := strings.TrimSpace(os.Getenv("HERMES_MODEL")); v != "" {
		cfg.Model = v
	}
	if v := strings.TrimSpace(os.Getenv("HERMES_SKIN")); v != "" {
		cfg.Skin = v
	}
	if v := strings.TrimSpace(os.Getenv("HERMES_TOOLSET")); v != "" {
		cfg.Toolset = v
	}
	if v := strings.TrimSpace(cfg.Getenv("HERMES_YOLO_MODE")); v == "1" || strings.EqualFold(v, "true") {
		cfg.SetYolo(true)
	}
	if v := strings.TrimSpace(cfg.Getenv("HERMES_YOLO")); v == "1" || strings.EqualFold(v, "true") {
		cfg.SetYolo(true)
	}
}

// ParseDotEnv parses a KEY=VALUE .env file.
func ParseDotEnv(content string) map[string]string {
	out := make(map[string]string)
	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if k != "" {
			out[k] = v
		}
	}
	return out
}

// parseSimpleYAML extracts dotted scalar keys and basic mcp_servers blocks without external YAML deps.
// Supports both map-keyed `mcp_servers: { name: { ... } }` and YAML sequence-of-maps
// `mcp_servers: [ { name: local-tools, command: npx, env: { ... } }, ... ]`.
func parseSimpleYAML(content string, cfg *Config) {
	var stack []struct {
		indent int
		key    string
	}

	// Sequence-of-maps tracking for `mcp_servers:` list entries.
	inMCPSeq := false
	mcpSeqBaseIndent := -1
	mcpSeqItemIndent := -1
	var currentSeqItem *MCPServerConfig
	seqSubSection := "" // "args", "env", "headers", or ""
	seqSubIndent := -1

	flushSeqItem := func() {
		if currentSeqItem == nil {
			return
		}
		name := strings.TrimSpace(currentSeqItem.Name)
		if name != "" {
			currentSeqItem.Name = name
			if currentSeqItem.Env == nil {
				currentSeqItem.Env = map[string]string{}
			}
			if currentSeqItem.Headers == nil {
				currentSeqItem.Headers = map[string]string{}
			}
			cfg.MCPServers[name] = *currentSeqItem
		}
		currentSeqItem = nil
		seqSubSection = ""
		seqSubIndent = -1
	}

	applySeqField := func(srv *MCPServerConfig, k, v string) {
		switch k {
		case "name":
			srv.Name = v
		case "command":
			srv.Command = v
		case "args":
			if parsed := parseFlowList(v); len(parsed) > 0 {
				srv.Args = parsed
			}
		case "url":
			srv.URL = v
		case "enabled":
			srv.Enabled = parseBoolish(v)
		}
	}

	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		raw := sc.Text()
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))

		// If we are inside an mcp_servers sequence-of-maps, check whether this line
		// still belongs to the sequence or exits back to an outer block.
		if inMCPSeq {
			if indent <= mcpSeqBaseIndent && !strings.HasPrefix(trimmed, "-") {
				flushSeqItem()
				inMCPSeq = false
				mcpSeqBaseIndent = -1
				mcpSeqItemIndent = -1
			} else if strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
				// Could be a new server entry or an args list item inside the current server.
				if seqSubSection == "args" && indent >= seqSubIndent && currentSeqItem != nil {
					item := unquoteYAML(stripInlineComment(strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))))
					if item != "" {
						currentSeqItem.Args = append(currentSeqItem.Args, item)
					}
					continue
				}
				// Start a new mcp_servers sequence entry.
				flushSeqItem()
				srv := MCPServerConfig{Enabled: true, Env: map[string]string{}, Headers: map[string]string{}}
				currentSeqItem = &srv
				mcpSeqItemIndent = indent
				seqSubSection = ""
				seqSubIndent = -1
				rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
				if rest != "" {
					if k, v, ok := strings.Cut(rest, ":"); ok {
						k = strings.TrimSpace(k)
						v = strings.TrimSpace(v)
						if v == "" {
							seqSubSection = k
							seqSubIndent = indent + 2
						} else {
							applySeqField(currentSeqItem, k, unquoteYAML(stripInlineComment(v)))
						}
					}
				}
				continue
			} else if currentSeqItem != nil && indent > mcpSeqItemIndent {
				// Key-value inside current sequence item (either top-level field or nested env/headers).
				if seqSubSection != "" && indent <= seqSubIndent {
					seqSubSection = ""
					seqSubIndent = -1
				}
				k, v, ok := strings.Cut(trimmed, ":")
				if !ok {
					continue
				}
				k = strings.TrimSpace(k)
				v = strings.TrimSpace(v)
				if seqSubSection == "env" && v != "" {
					currentSeqItem.Env[k] = unquoteYAML(stripInlineComment(v))
					continue
				}
				if seqSubSection == "headers" && v != "" {
					currentSeqItem.Headers[k] = unquoteYAML(stripInlineComment(v))
					continue
				}
				if v == "" {
					seqSubSection = k
					seqSubIndent = indent
					continue
				}
				seqSubSection = ""
				seqSubIndent = -1
				applySeqField(currentSeqItem, k, unquoteYAML(stripInlineComment(v)))
				continue
			} else {
				flushSeqItem()
				inMCPSeq = false
				mcpSeqBaseIndent = -1
				mcpSeqItemIndent = -1
			}
		}

		// Handle list items under mcp_servers (sequence-of-maps), mcp_servers.<name>.args, or disabled_toolsets.
		if strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
			for len(stack) > 0 && stack[len(stack)-1].indent > indent {
				stack = stack[:len(stack)-1]
			}
			prefix := currentPrefix(stack)
			if prefix == "mcp_servers" {
				inMCPSeq = true
				mcpSeqBaseIndent = stack[len(stack)-1].indent
				mcpSeqItemIndent = indent
				srv := MCPServerConfig{Enabled: true, Env: map[string]string{}, Headers: map[string]string{}}
				currentSeqItem = &srv
				seqSubSection = ""
				seqSubIndent = -1
				rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
				if rest != "" {
					if k, v, ok := strings.Cut(rest, ":"); ok {
						k = strings.TrimSpace(k)
						v = strings.TrimSpace(v)
						if v == "" {
							seqSubSection = k
							seqSubIndent = indent + 2
						} else {
							applySeqField(currentSeqItem, k, unquoteYAML(stripInlineComment(v)))
						}
					}
				}
				continue
			}
			item := unquoteYAML(stripInlineComment(strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))))
			if prefix == "disabled_toolsets" {
				cfg.DisabledTools = append(cfg.DisabledTools, item)
			} else if prefix == "approvals.deny" {
				if item != "" {
					cfg.ApprovalDeny = append(cfg.ApprovalDeny, item)
				}
			} else if prefix == "terminal.env_passthrough" {
				if item != "" {
					cfg.TerminalEnvPassthrough = append(cfg.TerminalEnvPassthrough, item)
				}
			} else if strings.HasPrefix(prefix, "mcp_servers.") && strings.HasSuffix(prefix, ".args") {
				parts := strings.Split(prefix, ".")
				if len(parts) == 3 {
					srv := ensureMCPServer(cfg, parts[1])
					srv.Args = append(srv.Args, item)
					cfg.MCPServers[parts[1]] = srv
				}
			}
			continue
		}
		k, v, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		if v == "" {
			stack = append(stack, struct {
				indent int
				key    string
			}{indent: indent, key: k})
			continue
		}
		v = unquoteYAML(stripInlineComment(v))
		fullKey := k
		if p := currentPrefix(stack); p != "" {
			fullKey = p + "." + k
		}
		cfg.Raw[fullKey] = v
		if strings.HasPrefix(fullKey, "approvals.tools.") {
			if cfg.ApprovalTools == nil {
				cfg.ApprovalTools = make(map[string]string)
			}
			cfg.ApprovalTools[strings.TrimPrefix(fullKey, "approvals.tools.")] = v
		}
		applyScalar(cfg, fullKey, v)
	}
	flushSeqItem()
}

func currentPrefix(stack []struct {
	indent int
	key    string
}) string {
	if len(stack) == 0 {
		return ""
	}
	parts := make([]string, len(stack))
	for i, s := range stack {
		parts[i] = s.key
	}
	return strings.Join(parts, ".")
}

func stripInlineComment(v string) string {
	if len(v) > 0 && (v[0] == '"' || v[0] == '\'') {
		return v
	}
	if idx := strings.Index(v, " #"); idx >= 0 {
		return strings.TrimSpace(v[:idx])
	}
	return v
}

func unquoteYAML(v string) string {
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		return v[1 : len(v)-1]
	}
	return v
}

func applyScalar(cfg *Config, key, val string) {
	switch key {
	case "model", "model.default":
		cfg.Model = val
	case "model.provider", "provider":
		cfg.Provider = val
	case "model.base_url", "base_url":
		cfg.BaseURL = val
	case "display.skin", "skin":
		cfg.Skin = val
	case "toolset", "default_toolset":
		cfg.Toolset = val
	case "memory.memory_char_limit":
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			cfg.MemoryLimit = n
		}
	case "memory.user_char_limit":
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			cfg.UserLimit = n
		}
	case "tool_output.max_bytes":
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			cfg.MaxOutputBytes = n
		}
	case "tool_output.max_lines":
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			cfg.MaxOutputLines = n
		}
	case "tool_output.max_line_length":
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			cfg.MaxLineLength = n
		}
	case "delegation.max_spawn_depth":
		if n, err := strconv.Atoi(val); err == nil && n >= 0 {
			cfg.MaxSpawnDepth = n
		}
	case "delegation.max_concurrent_children":
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			cfg.MaxConcurrent = n
		}
	case "yolo", "approvals.yolo":
		cfg.SetYolo(parseBoolish(val))
	case "approvals.mode":
		cfg.ApprovalMode = NormalizeApprovalMode(val)
	case "approvals.timeout":
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			cfg.ApprovalTimeoutSec = n
		}
	case "approvals.deny":
		if parsed := parseFlowList(val); len(parsed) > 0 {
			cfg.ApprovalDeny = append(cfg.ApprovalDeny, parsed...)
		}
	case "approvals.smart_policy":
		cfg.ApprovalSmartPolicy = val
	case "approvals.denial_breaker_threshold":
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			cfg.ApprovalDenialBreaker = n
		}
	case "approvals.cron_mode":
		cfg.ApprovalCronMode = NormalizeBinaryApprovalMode(val)
	case "approvals.single_query_mode":
		cfg.ApprovalSingleQueryMode = NormalizeBinaryApprovalMode(val)
	case "approvals.unattended_mode":
		cfg.ApprovalUnattendedMode = NormalizeBinaryApprovalMode(val)
	case "memory.review_changes", "memory.review", "memory.approval_gate":
		cfg.MemoryReviewChanges = parseBoolish(val)
	case "security.redact_secrets":
		b := parseBoolish(val)
		cfg.RedactSecrets = &b
	case "security.redact_phone_numbers":
		b := parseBoolish(val)
		cfg.RedactPhoneNumbers = &b
	case "terminal.env_passthrough":
		if parsed := parseFlowList(val); len(parsed) > 0 {
			cfg.TerminalEnvPassthrough = append(cfg.TerminalEnvPassthrough, parsed...)
		}
	}
	if strings.HasPrefix(key, "mcp_servers.") {
		parts := strings.Split(key, ".")
		if len(parts) >= 3 {
			name := parts[1]
			srv := ensureMCPServer(cfg, name)
			switch parts[2] {
			case "command":
				srv.Command = val
			case "args":
				if parsed := parseFlowList(val); len(parsed) > 0 {
					srv.Args = parsed
				}
			case "url":
				srv.URL = val
			case "enabled":
				srv.Enabled = parseBoolish(val)
			case "env":
				if len(parts) == 4 {
					srv.Env[parts[3]] = val
				}
			case "headers":
				if len(parts) == 4 {
					srv.Headers[parts[3]] = val
				}
			}
			cfg.MCPServers[name] = srv
		}
	}
}

func ensureMCPServer(cfg *Config, name string) MCPServerConfig {
	srv, ok := cfg.MCPServers[name]
	if !ok {
		srv = MCPServerConfig{Name: name, Enabled: true, Env: map[string]string{}, Headers: map[string]string{}}
	}
	if srv.Env == nil {
		srv.Env = map[string]string{}
	}
	if srv.Headers == nil {
		srv.Headers = map[string]string{}
	}
	return srv
}

func parseBoolish(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "false", "no", "off", "0", "":
		return false
	default:
		return true
	}
}

func parseFlowList(v string) []string {
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(v, "[") || !strings.HasSuffix(v, "]") {
		return nil
	}
	inner := strings.TrimSpace(v[1 : len(v)-1])
	if inner == "" {
		return nil
	}
	rawParts := strings.Split(inner, ",")
	out := make([]string, 0, len(rawParts))
	for _, part := range rawParts {
		if item := unquoteYAML(strings.TrimSpace(part)); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// SetKey writes or updates a simple top-level key in config.yaml atomically
// under a 0700 directory with mode 0600 (matching upstream hermes_cli/config.py).
func SetKey(configFile, key, value string) error {
	if err := os.MkdirAll(filepath.Dir(configFile), 0o700); err != nil {
		return err
	}
	var lines []string
	if raw, err := os.ReadFile(configFile); err == nil {
		lines = strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	}
	prefix := key + ":"
	replaced := false
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), prefix) && !strings.HasPrefix(l, " ") {
			lines[i] = key + ": " + value
			replaced = true
			break
		}
	}
	if !replaced {
		lines = append(lines, key+": "+value)
	}
	out := strings.Join(lines, "\n") + "\n"
	tmp, err := os.CreateTemp(filepath.Dir(configFile), "config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if _, err := tmp.WriteString(out); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, configFile)
}

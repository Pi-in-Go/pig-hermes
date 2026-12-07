package config

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// CurrentConfigVersion is the latest config schema version supported by MigrateFile.
const (
	SupportFloorVersion  = 12
	CurrentConfigVersion = 40
)

var (
	envRefRe          = regexp.MustCompile(`\$\{([^}]+)\}`)
	nonEnvSecretRefRe = regexp.MustCompile(`^[a-z][a-z0-9_-]*:`)
)

// ExpandEnvRefs expands `${VAR}` and `${env:VAR}` in s using lookup (defaulting to os.LookupEnv).
// Non-env secret refs (e.g. `${bitwarden:FOO}`) and unresolved variables stay verbatim,
// matching upstream hermes_cli/config.py:_expand_env_vars.
func ExpandEnvRefs(s string, lookup func(string) (string, bool)) string {
	if !strings.Contains(s, "${") {
		return s
	}
	if lookup == nil {
		lookup = os.LookupEnv
	}
	return envRefRe.ReplaceAllStringFunc(s, func(raw string) string {
		m := envRefRe.FindStringSubmatch(raw)
		if len(m) < 2 {
			return raw
		}
		inner := strings.TrimSpace(m[1])
		name := envRefVarName(inner)
		if name == "" {
			return raw
		}
		if val, ok := lookup(name); ok {
			return val
		}
		return raw
	})
}

func envRefVarName(ref string) string {
	ref = strings.TrimSpace(ref)
	if strings.HasPrefix(ref, "env:") {
		return strings.TrimSpace(ref[len("env:"):])
	}
	if strings.Contains(ref, ":") && nonEnvSecretRefRe.MatchString(ref) {
		return ""
	}
	return ref
}

// expandConfigEnvVars expands ${VAR} and ${env:VAR} across all loaded scalar values in cfg.
func expandConfigEnvVars(cfg *Config) {
	if cfg == nil {
		return
	}
	lookup := func(name string) (string, bool) {
		if v, ok := os.LookupEnv(name); ok {
			return v, true
		}
		if cfg.Raw != nil {
			if v, ok := cfg.Raw["env."+name]; ok {
				return v, true
			}
		}
		return "", false
	}
	cfg.Model = ExpandEnvRefs(cfg.Model, lookup)
	cfg.Provider = ExpandEnvRefs(cfg.Provider, lookup)
	cfg.BaseURL = ExpandEnvRefs(cfg.BaseURL, lookup)
	cfg.Skin = ExpandEnvRefs(cfg.Skin, lookup)
	cfg.Toolset = ExpandEnvRefs(cfg.Toolset, lookup)
	for k, v := range cfg.Raw {
		if strings.HasPrefix(k, "env.") {
			continue
		}
		if expanded := ExpandEnvRefs(v, lookup); expanded != v {
			cfg.Raw[k] = expanded
		}
	}
	for name, srv := range cfg.MCPServers {
		srv.Command = ExpandEnvRefs(srv.Command, lookup)
		srv.URL = ExpandEnvRefs(srv.URL, lookup)
		for i, a := range srv.Args {
			srv.Args[i] = ExpandEnvRefs(a, lookup)
		}
		for ek, ev := range srv.Env {
			srv.Env[ek] = ExpandEnvRefs(ev, lookup)
		}
		for hk, hv := range srv.Headers {
			srv.Headers[hk] = ExpandEnvRefs(hv, lookup)
		}
		cfg.MCPServers[name] = srv
	}
}

// MigrationResult summarizes changes applied by MigrateFile.
type MigrationResult struct {
	FromVersion int
	ToVersion   int
	Applied     []string
	BelowFloor  bool
	Message     string
}

// MigrateFile runs upstream-aligned config.yaml schema migrations on configFile.
// Configs with _config_version > 0 and < SupportFloorVersion (12) are left untouched
// with BelowFloor=true.
func MigrateFile(configFile string) (MigrationResult, error) {
	rawBytes, err := os.ReadFile(configFile)
	if err != nil {
		if os.IsNotExist(err) {
			return MigrationResult{ToVersion: CurrentConfigVersion, Message: "no config.yaml to migrate"}, nil
		}
		return MigrationResult{}, err
	}
	cfg := Default()
	parseSimpleYAML(string(rawBytes), cfg)

	curVer := 0
	if rawVer := strings.TrimSpace(cfg.Raw["_config_version"]); rawVer != "" {
		if n, convErr := strconv.Atoi(rawVer); convErr == nil {
			curVer = n
		}
	}
	res := MigrationResult{FromVersion: curVer, ToVersion: curVer}
	if curVer > 0 && curVer < SupportFloorVersion {
		res.BelowFloor = true
		res.Message = fmt.Sprintf("This config predates version %d and cannot be auto-migrated; back up %s and run `pig-hermes setup` or set `_config_version: %d`.", SupportFloorVersion, configFile, SupportFloorVersion)
		return res, nil
	}
	if curVer >= CurrentConfigVersion {
		res.Message = fmt.Sprintf("config.yaml is already at version %d", curVer)
		return res, nil
	}

	// Table-driven stale-default migrations matching upstream hermes_cli/config_migrations.py.
	type step struct {
		ver     int
		key     string
		oldVal  string
		newVal  string
		summary string
	}
	steps := []step{
		{25, "model_catalog.ttl_hours", "24", "1", "model_catalog.ttl_hours 24->1"},
		{31, "agent.verify_on_stop", "auto", "false", "agent.verify_on_stop=false (was: auto)"},
		{32, "agent.verify_on_stop", "true", "false", "agent.verify_on_stop=false (was: true)"},
		{35, "display.background_process_notifications", "all", "concise", "display.background_process_notifications=concise (was: all)"},
		{36, "delegation.max_iterations", "50", "250", "delegation.max_iterations=250 (was: 50)"},
		{37, "delegation.max_concurrent_children", "3", "10", "delegation.max_concurrent_children=10 (was: 3)"},
	}

	for _, st := range steps {
		if curVer >= st.ver {
			continue
		}
		cur, exists := cfg.Raw[st.key]
		if !exists {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(cur), st.oldVal) {
			if err := SetKey(configFile, st.key, st.newVal); err != nil {
				return res, err
			}
			cfg.Raw[st.key] = st.newVal
			res.Applied = append(res.Applied, st.summary)
		}
	}

	if err := SetKey(configFile, "_config_version", strconv.Itoa(CurrentConfigVersion)); err != nil {
		return res, err
	}
	res.ToVersion = CurrentConfigVersion
	if len(res.Applied) == 0 {
		res.Message = fmt.Sprintf("Updated _config_version %d -> %d (no keys needed rewriting)", curVer, CurrentConfigVersion)
	} else {
		res.Message = fmt.Sprintf("Migrated config.yaml v%d -> v%d: %s", curVer, CurrentConfigVersion, strings.Join(res.Applied, "; "))
	}
	return res, nil
}

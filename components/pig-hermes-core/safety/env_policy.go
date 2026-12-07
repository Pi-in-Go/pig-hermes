package safety

import (
	"strings"
)

// ProviderEnvBlocklist mirrors upstream tools/environments/local_env_policy.py:26-65,85-154
// (`DEPLOYMENT_STAMP_ENV`, `_STATIC_PROVIDER_ENV_BLOCKLIST`, `_AWS_SDK_CREDENTIAL_ENV_VARS`,
// and adapter secret env names). All keys are stored upper-cased for case-insensitive lookup.
var ProviderEnvBlocklist = map[string]bool{
	// DEPLOYMENT_STAMP_ENV (local_env_policy.py:26)
	"GATEWAY_STATUS_REPORT_URL": true,
	"GATEWAY_RELAY_SLEEP_URL":   true,

	// _AWS_SDK_CREDENTIAL_ENV_VARS (local_env_policy.py:20)
	"AWS_BEARER_TOKEN_BEDROCK": true,

	// _STATIC_PROVIDER_ENV_BLOCKLIST (local_env_policy.py:28-65)
	"OPENAI_BASE_URL":                      true,
	"OPENAI_API_KEY":                       true,
	"OPENAI_API_BASE":                      true,
	"OPENAI_ORG_ID":                        true,
	"OPENAI_ORGANIZATION":                  true,
	"OPENROUTER_API_KEY":                   true,
	"ANTHROPIC_BASE_URL":                   true,
	"ANTHROPIC_API_KEY":                    true,
	"ANTHROPIC_TOKEN":                      true,
	"LLM_MODEL":                            true,
	"GOOGLE_API_KEY":                       true,
	"GEMINI_API_KEY":                       true,
	"GEMINI_BASE_URL":                      true,
	"VERTEX_CREDENTIALS_PATH":              true,
	"GOOGLE_APPLICATION_CREDENTIALS":       true,
	"DEEPSEEK_API_KEY":                     true,
	"MISTRAL_API_KEY":                      true,
	"GROQ_API_KEY":                         true,
	"TOGETHER_API_KEY":                     true,
	"PERPLEXITY_API_KEY":                   true,
	"COHERE_API_KEY":                       true,
	"FIREWORKS_API_KEY":                    true,
	"XAI_API_KEY":                          true,
	"HELICONE_API_KEY":                     true,
	"PARALLEL_API_KEY":                     true,
	"FIRECRAWL_API_KEY":                    true,
	"FIRECRAWL_API_URL":                    true,
	"TELEGRAM_HOME_CHANNEL":                true,
	"TELEGRAM_HOME_CHANNEL_NAME":           true,
	"DISCORD_HOME_CHANNEL":                 true,
	"DISCORD_HOME_CHANNEL_NAME":            true,
	"DISCORD_REQUIRE_MENTION":              true,
	"DISCORD_FREE_RESPONSE_CHANNELS":       true,
	"DISCORD_AUTO_THREAD":                  true,
	"SLACK_HOME_CHANNEL":                   true,
	"SLACK_HOME_CHANNEL_NAME":              true,
	"SLACK_ALLOWED_USERS":                  true,
	"WHATSAPP_ENABLED":                     true,
	"WHATSAPP_MODE":                        true,
	"WHATSAPP_ALLOWED_USERS":               true,
	"SIGNAL_HTTP_URL":                      true,
	"SIGNAL_ACCOUNT":                       true,
	"SIGNAL_ALLOWED_USERS":                 true,
	"SIGNAL_GROUP_ALLOWED_USERS":           true,
	"SIGNAL_HOME_CHANNEL":                  true,
	"SIGNAL_HOME_CHANNEL_NAME":             true,
	"SIGNAL_IGNORE_STORIES":                true,
	"EMAIL_ADDRESS":                        true,
	"EMAIL_PASSWORD":                       true,
	"EMAIL_IMAP_HOST":                      true,
	"EMAIL_SMTP_HOST":                      true,
	"EMAIL_HOME_ADDRESS":                   true,
	"EMAIL_HOME_ADDRESS_NAME":              true,
	"HERMES_DASHBOARD_SESSION_TOKEN":       true,
	"HERMES_TUI_SIDECAR_URL":               true,
	"HERMES_TUI_GATEWAY_URL":               true,
	"GATEWAY_ALLOWED_USERS":                true,
	"GH_TOKEN":                             true,
	"GITHUB_APP_ID":                        true,
	"GITHUB_APP_PRIVATE_KEY_PATH":          true,
	"GITHUB_APP_INSTALLATION_ID":           true,
	"MODAL_TOKEN_ID":                       true,
	"MODAL_TOKEN_SECRET":                   true,
	"DAYTONA_API_KEY":                      true,
	"GATEWAY_RELAY_ID":                     true,
	"GATEWAY_RELAY_SECRET":                 true,
	"GATEWAY_RELAY_DELIVERY_KEY":           true,
	"VERCEL_OIDC_TOKEN":                    true,
	"VERCEL_TOKEN":                         true,
	"VERCEL_PROJECT_ID":                    true,
	"VERCEL_TEAM_ID":                       true,
	"NOUS_API_KEY":                         true,
	"QWEN_API_KEY":                         true,
	"HERMES_ANON_API_SECRET":               true,
	"HERMES_DASHBOARD_BASIC_AUTH_PASSWORD": true,
	"HERMES_DASHBOARD_BASIC_AUTH_SECRET":   true,
	"HERMES_DASHBOARD_DRAIN_SECRET":        true,
	"HERMES_DASHBOARD_OIDC_CLIENT_SECRET":  true,
	"HERMES_MEET_REALTIME_KEY":             true,

	// _ADAPTER_SECRET_ENV (local_env_policy.py:140-147) & common messaging/provider keys
	"MSGRAPH_CLIENT_SECRET":        true,
	"MSGRAPH_WEBHOOK_CLIENT_STATE": true,
	"QQ_STT_API_KEY":               true,
	"FEISHU_ENCRYPT_KEY":           true,
	"FEISHU_VERIFICATION_TOKEN":    true,
	"YUANBAO_APP_KEY":              true,
	"TELEGRAM_BOT_TOKEN":           true,
	"DISCORD_BOT_TOKEN":            true,
	"SLACK_BOT_TOKEN":              true,
	"SLACK_APP_TOKEN":              true,
	"BWS_ACCESS_TOKEN":             true,
	"OP_SERVICE_ACCOUNT_TOKEN":     true,
}

// ActiveVenvMarkerVars mirrors upstream tools/environments/local_env_policy.py:353.
var ActiveVenvMarkerVars = map[string]bool{
	"VIRTUAL_ENV":  true,
	"CONDA_PREFIX": true,
	"PYTHONHOME":   true,
}

// SupervisedProcessIdentityVars mirrors upstream tools/environments/local_env_policy.py:365-367.
var SupervisedProcessIdentityVars = map[string]bool{
	"HERMES_LAUNCHD_LABEL":               true,
	"HERMES_GATEWAY_EXTERNAL_SUPERVISOR": true,
	"NOTIFY_SOCKET":                      true,
	"WATCHDOG_USEC":                      true,
	"WATCHDOG_PID":                       true,
}

var safeEnvKeep = map[string]bool{
	"PATH":           true,
	"HOME":           true,
	"TMPDIR":         true,
	"TEMP":           true,
	"TMP":            true,
	"LANG":           true,
	"LC_ALL":         true,
	"TERM":           true,
	"HERMES_HOME":    true,
	"HERMES_PROFILE": true,
	"USER":           true,
	"SHELL":          true,
	"PWD":            true,
	"SYSTEMROOT":     true,
	"COMSPEC":        true,
	"PATHEXT":        true,
	"WINDIR":         true,
}

var sensitiveEnvSubstrings = []string{
	"KEY",
	"TOKEN",
	"SECRET",
	"PASSWORD",
	"PASSWD",
	"CREDENTIAL",
	"AUTH",
	"DSN",
	"WEBHOOK",
	"CREDS",
	"BEARER",
	"APIKEY",
	"COOKIE",
	"PAT",
	"DATABASE_URL",
}

// IsHermesInternalSecret mirrors upstream tools/environments/local_env_policy.py:397-418:
// dynamic Hermes-internal secrets that are always stripped regardless of env_passthrough.
func IsHermesInternalSecret(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return true
	}
	if strings.HasPrefix(upper, "HERMES_BRIDGED_") {
		return true
	}
	if strings.HasPrefix(upper, "AUXILIARY_") && (strings.HasSuffix(upper, "_API_KEY") || strings.HasSuffix(upper, "_BASE_URL")) {
		return true
	}
	if upper == "HERMES_MODEL_API_KEY" || upper == "HERMES_DELEGATION_API_KEY" {
		return true
	}
	if (strings.HasPrefix(upper, "HERMES_CUSTOM_") || strings.HasPrefix(upper, "HERMES_PROVIDER_")) && strings.HasSuffix(upper, "_API_KEY") {
		return true
	}
	if strings.HasPrefix(upper, "GATEWAY_RELAY_") && (strings.HasSuffix(upper, "_SECRET") || strings.HasSuffix(upper, "_KEY") || strings.HasSuffix(upper, "_TOKEN")) {
		return true
	}
	return false
}

// IsProviderEnvBlocklisted mirrors upstream tools/environments/local_env_policy.py:249-262.
// Case-folded so Windows case-insensitive env vars cannot bypass the blocklist.
// CLAUDE_CODE_OAUTH_TOKEN is explicitly excluded per upstream local_env_policy.py:118.
func IsProviderEnvBlocklisted(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return true
	}
	if upper == "CLAUDE_CODE_OAUTH_TOKEN" {
		return false
	}
	return ProviderEnvBlocklist[upper]
}

// IsCredentialShapedEnvKey returns true when key matches a credential-shaped substring
// (excluding safeEnvKeep and CLAUDE_CODE_OAUTH_TOKEN).
func IsCredentialShapedEnvKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return true
	}
	if safeEnvKeep[upper] || upper == "CLAUDE_CODE_OAUTH_TOKEN" {
		return false
	}
	for _, sub := range sensitiveEnvSubstrings {
		if strings.Contains(upper, sub) {
			return true
		}
	}
	return false
}

// ScrubChildEnv filters an environment slice (KEY=VAL) for spawned child processes
// (terminal, background processes, execute_code, persistent code kernel, plugins,
// browser CLI, shell hooks, git checkpoints).
//
// Rules (matching upstream tools/environments/local.py:282-356, local_env_policy.py,
// and tools/env_passthrough.py:46-141):
//  1. Hermes-internal dynamic secrets (`AUXILIARY_*_API_KEY`/`_BASE_URL`, `HERMES_MODEL_API_KEY`,
//     `HERMES_CUSTOM_*_API_KEY`, `GATEWAY_RELAY_*`, `HERMES_BRIDGED_*`) are ALWAYS stripped.
//  2. `ProviderEnvBlocklist` names (including `OPENAI_BASE_URL`, `ANTHROPIC_BASE_URL`,
//     `LLM_MODEL`, `EMAIL_ADDRESS`, `GOOGLE_APPLICATION_CREDENTIALS`, `GH_TOKEN`, etc.)
//     are ALWAYS stripped and CANNOT be re-allowed by `envPassthrough` (GHSA-rhgp-j443-p4rf).
//  3. Active venv markers (`VIRTUAL_ENV`, `CONDA_PREFIX`, `PYTHONHOME`) and supervised
//     process identity vars (`NOTIFY_SOCKET`, `WATCHDOG_*`, `HERMES_LAUNCHD_LABEL`, etc.)
//     are stripped.
//  4. Non-blocklisted credential-shaped env vars (e.g. `MY_CUSTOM_API_KEY`, `TENOR_API_KEY`)
//     are stripped by default, UNLESS explicitly listed in `envPassthrough`
//     (matching `terminal.env_passthrough` in config.yaml).
func ScrubChildEnv(environ []string, envPassthrough []string) []string {
	allow := make(map[string]bool, len(envPassthrough))
	for _, name := range envPassthrough {
		n := strings.ToUpper(strings.TrimSpace(name))
		if n == "" || IsHermesInternalSecret(n) || IsProviderEnvBlocklisted(n) {
			// GHSA-rhgp-j443-p4rf: blocklisted / internal credentials can never be passed through.
			continue
		}
		allow[n] = true
	}
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(strings.TrimSpace(k))
		if upper == "" {
			continue
		}
		if IsHermesInternalSecret(upper) || IsProviderEnvBlocklisted(upper) {
			continue
		}
		if ActiveVenvMarkerVars[upper] || SupervisedProcessIdentityVars[upper] {
			continue
		}
		if IsCredentialShapedEnvKey(upper) && !allow[upper] {
			continue
		}
		out = append(out, kv)
	}
	return out
}

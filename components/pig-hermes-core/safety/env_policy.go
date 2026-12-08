package safety

import (
	"strings"
	"sync"
)

// HermesProviderEnvForcePrefix mirrors upstream tools/environments/local_env_policy.py:13
// (`_HERMES_PROVIDER_ENV_FORCE_PREFIX`). A caller passing `_HERMES_FORCE_<NAME>=<VAL>`
// in caller-supplied extra env unwraps it to `<NAME>=<VAL>` unless `<NAME>` is a
// Hermes-internal secret (tools/environments/local.py:297-303).
const HermesProviderEnvForcePrefix = "_HERMES_FORCE_"

// ProviderEnvBlocklist mirrors upstream tools/environments/local_env_policy.py:20-154
// (`_HERMES_PROVIDER_ENV_BLOCKLIST = _PROVIDER_ENV_BLOCKLIST | _ADAPTER_SECRET_ENV`):
// static provider/tool/gateway blocklist + PROVIDER_REGISTRY api_key/base_url vars +
// AWS SDK Bedrock token (`AWS_BEARER_TOKEN_BEDROCK`) + OPTIONAL_ENV_VARS tool/messaging/
// password settings + secret-source bootstrap tokens + left-core + adapter secret env,
// with `CLAUDE_CODE_OAUTH_TOKEN` explicitly excluded (local_env_policy.py:118).
// All 454 entries are stored upper-cased for case-insensitive matching (local_env_policy.py:249-262).
var ProviderEnvBlocklist = map[string]bool{
	"A2A_AGENT_NAME":                                true,
	"A2A_ALLOW_ALL_USERS":                           true,
	"A2A_BEARER_TOKEN":                              true,
	"A2A_HOME_CHANNEL":                              true,
	"A2A_HOST":                                      true,
	"A2A_PEER_TOKENS":                               true,
	"A2A_PORT":                                      true,
	"A2A_PUSH_SECRET":                               true,
	"ACTUAL_API_KEY":                                true,
	"ACTUAL_BASE_URL":                               true,
	"AI_GATEWAY_API_KEY":                            true,
	"AI_GATEWAY_BASE_URL":                           true,
	"ALIBABA_CODING_PLAN_API_KEY":                   true,
	"ALIBABA_CODING_PLAN_BASE_URL":                  true,
	"ALIBABA_CODING_PLAN_CN_API_KEY":                true,
	"ALIBABA_CODING_PLAN_CN_BASE_URL":               true,
	"ALIBABA_TOKEN_PLAN_API_KEY":                    true,
	"ALIBABA_TOKEN_PLAN_BASE_URL":                   true,
	"ALIBABA_TOKEN_PLAN_CN_API_KEY":                 true,
	"ALIBABA_TOKEN_PLAN_CN_BASE_URL":                true,
	"ANTHROPIC_API_KEY":                             true,
	"ANTHROPIC_BASE_URL":                            true,
	"ANTHROPIC_TOKEN":                               true,
	"API_SERVER_ENABLED":                            true,
	"API_SERVER_HOST":                               true,
	"API_SERVER_KEY":                                true,
	"API_SERVER_MODEL_NAME":                         true,
	"API_SERVER_PORT":                               true,
	"ARCEEAI_API_KEY":                               true,
	"ARCEE_BASE_URL":                                true,
	"AWS_BEARER_TOKEN_BEDROCK":                      true,
	"AZURE_FOUNDRY_API_KEY":                         true,
	"AZURE_FOUNDRY_BASE_URL":                        true,
	"BEDROCK_BASE_URL":                              true,
	"BLUEBUBBLES_ALLOWED_USERS":                     true,
	"BLUEBUBBLES_ALLOW_ALL_USERS":                   true,
	"BLUEBUBBLES_HOME_CHANNEL":                      true,
	"BLUEBUBBLES_HOME_CHANNEL_NAME":                 true,
	"BLUEBUBBLES_MENTION_PATTERNS":                  true,
	"BLUEBUBBLES_PASSWORD":                          true,
	"BLUEBUBBLES_REQUIRE_MENTION":                   true,
	"BLUEBUBBLES_SEND_READ_RECEIPTS":                true,
	"BLUEBUBBLES_SERVER_URL":                        true,
	"BLUEBUBBLES_WEBHOOK_HOST":                      true,
	"BLUEBUBBLES_WEBHOOK_PATH":                      true,
	"BLUEBUBBLES_WEBHOOK_PORT":                      true,
	"BRAVE_SEARCH_API_KEY":                          true,
	"BROWSERBASE_API_KEY":                           true,
	"BROWSERBASE_PROJECT_ID":                        true,
	"BROWSER_USE_API_KEY":                           true,
	"BRV_API_KEY":                                   true,
	"BUZZ_ALLOWED_USERS":                            true,
	"BUZZ_ALLOW_ALL_USERS":                          true,
	"BUZZ_AUTH_TAG":                                 true,
	"BUZZ_CHANNELS":                                 true,
	"BUZZ_CLI_PATH":                                 true,
	"BUZZ_CREDENTIALS_FILE":                         true,
	"BUZZ_HOME_CHANNEL":                             true,
	"BUZZ_POLL_INTERVAL":                            true,
	"BUZZ_PRIVATE_KEY":                              true,
	"BUZZ_RELAY_URL":                                true,
	"BUZZ_REPLY_IN_THREAD":                          true,
	"BUZZ_TRANSPORT":                                true,
	"BWS_ACCESS_TOKEN":                              true,
	"CAMOFOX_API_KEY":                               true,
	"CAMOFOX_URL":                                   true,
	"COHERE_API_KEY":                                true,
	"COMMANDCODE_ANTHROPIC_BASE_URL":                true,
	"COMMANDCODE_API_KEY":                           true,
	"COMMANDCODE_BASE_URL":                          true,
	"CONNECTOR_GATEWAY_URL":                         true,
	"COPILOT_ACP_BASE_URL":                          true,
	"COPILOT_API_BASE_URL":                          true,
	"COPILOT_GITHUB_TOKEN":                          true,
	"DASHSCOPE_API_KEY":                             true,
	"DASHSCOPE_BASE_URL":                            true,
	"DASHSCOPE_CN_BASE_URL":                         true,
	"DAYTONA_API_KEY":                               true,
	"DEEPINFRA_API_KEY":                             true,
	"DEEPINFRA_BASE_URL":                            true,
	"DEEPSEEK_API_KEY":                              true,
	"DEEPSEEK_BASE_URL":                             true,
	"DINGTALK_ALLOWED_USERS":                        true,
	"DINGTALK_CLIENT_ID":                            true,
	"DINGTALK_CLIENT_SECRET":                        true,
	"DINGTALK_HOME_CHANNEL":                         true,
	"DINGTALK_HOME_CHANNEL_NAME":                    true,
	"DINGTALK_WEBHOOK_URL":                          true,
	"DISCORD_ALLOWED_USERS":                         true,
	"DISCORD_ALLOW_ALL_USERS":                       true,
	"DISCORD_AUTO_THREAD":                           true,
	"DISCORD_BOT_TOKEN":                             true,
	"DISCORD_FREE_RESPONSE_CHANNELS":                true,
	"DISCORD_HOME_CHANNEL":                          true,
	"DISCORD_HOME_CHANNEL_NAME":                     true,
	"DISCORD_REPLY_TO_MODE":                         true,
	"DISCORD_REQUIRE_MENTION":                       true,
	"ELEVENLABS_API_KEY":                            true,
	"EMAIL_ADDRESS":                                 true,
	"EMAIL_ALLOWED_USERS":                           true,
	"EMAIL_AUTHSERV_ID":                             true,
	"EMAIL_HOME_ADDRESS":                            true,
	"EMAIL_HOME_ADDRESS_NAME":                       true,
	"EMAIL_IMAP_HOST":                               true,
	"EMAIL_PASSWORD":                                true,
	"EMAIL_SMTP_HOST":                               true,
	"EMAIL_SMTP_PORT":                               true,
	"EXA_API_KEY":                                   true,
	"FAL_KEY":                                       true,
	"FEISHU_ALLOWED_USERS":                          true,
	"FEISHU_ALLOW_ALL_USERS":                        true,
	"FEISHU_APP_ID":                                 true,
	"FEISHU_APP_SECRET":                             true,
	"FEISHU_DOMAIN":                                 true,
	"FEISHU_ENCRYPT_KEY":                            true,
	"FEISHU_HOME_CHANNEL":                           true,
	"FEISHU_HOME_CHANNEL_NAME":                      true,
	"FEISHU_VERIFICATION_TOKEN":                     true,
	"FIRECRAWL_API_KEY":                             true,
	"FIRECRAWL_API_URL":                             true,
	"FIRECRAWL_BROWSER_TTL":                         true,
	"FIRECRAWL_GATEWAY_URL":                         true,
	"FIREWORKS_API_KEY":                             true,
	"GATEWAY_ALLOWED_USERS":                         true,
	"GATEWAY_ALLOW_ALL_USERS":                       true,
	"GATEWAY_PROXY_KEY":                             true,
	"GATEWAY_PROXY_URL":                             true,
	"GATEWAY_RELAY_DELIVERY_KEY":                    true,
	"GATEWAY_RELAY_ID":                              true,
	"GATEWAY_RELAY_SECRET":                          true,
	"GATEWAY_RELAY_SLEEP_URL":                       true,
	"GATEWAY_STATUS_REPORT_URL":                     true,
	"GEMINI_API_KEY":                                true,
	"GEMINI_BASE_URL":                               true,
	"GH_TOKEN":                                      true,
	"GITHUB_APP_ID":                                 true,
	"GITHUB_APP_INSTALLATION_ID":                    true,
	"GITHUB_APP_PRIVATE_KEY_PATH":                   true,
	"GITHUB_TOKEN":                                  true,
	"GLM_API_KEY":                                   true,
	"GLM_BASE_URL":                                  true,
	"GMI_API_KEY":                                   true,
	"GMI_BASE_URL":                                  true,
	"GOOGLE_API_KEY":                                true,
	"GOOGLE_APPLICATION_CREDENTIALS":                true,
	"GOOGLE_CHAT_ALLOWED_USERS":                     true,
	"GOOGLE_CHAT_HOME_CHANNEL":                      true,
	"GOOGLE_CHAT_HTTP_EVENTS_AUDIENCE":              true,
	"GOOGLE_CHAT_HTTP_EVENTS_SERVICE_ACCOUNT_EMAIL": true,
	"GOOGLE_CHAT_HTTP_EVENTS_URL":                   true,
	"GOOGLE_CHAT_PROJECT_ID":                        true,
	"GOOGLE_CHAT_SERVICE_ACCOUNT_JSON":              true,
	"GOOGLE_CHAT_SUBSCRIPTION_NAME":                 true,
	"GROQ_API_KEY":                                  true,
	"HASS_TOKEN":                                    true,
	"HASS_URL":                                      true,
	"HELICONE_API_KEY":                              true,
	"HERMES_ANON_API_SECRET":                        true,
	"HERMES_DASHBOARD_BASIC_AUTH_PASSWORD":          true,
	"HERMES_DASHBOARD_BASIC_AUTH_SECRET":            true,
	"HERMES_DASHBOARD_DRAIN_SECRET":                 true,
	"HERMES_DASHBOARD_OIDC_CLIENT_SECRET":           true,
	"HERMES_DASHBOARD_SESSION_TOKEN":                true,
	"HERMES_LANGFUSE_BASE_URL":                      true,
	"HERMES_LANGFUSE_PUBLIC_KEY":                    true,
	"HERMES_LANGFUSE_SECRET_KEY":                    true,
	"HERMES_MEET_REALTIME_KEY":                      true,
	"HERMES_SIMPLEX_TEXT_BATCH_DELAY":               true,
	"HERMES_TUI_GATEWAY_URL":                        true,
	"HERMES_TUI_SIDECAR_URL":                        true,
	"HF_BASE_URL":                                   true,
	"HF_TOKEN":                                      true,
	"HINDSIGHT_API_KEY":                             true,
	"HINDSIGHT_API_URL":                             true,
	"HONCHO_API_KEY":                                true,
	"HONCHO_BASE_URL":                               true,
	"IRC_ALLOWED_USERS":                             true,
	"IRC_ALLOW_ALL_USERS":                           true,
	"IRC_CHANNEL":                                   true,
	"IRC_HOME_CHANNEL":                              true,
	"IRC_NICKNAME":                                  true,
	"IRC_NICKSERV_PASSWORD":                         true,
	"IRC_PORT":                                      true,
	"IRC_SERVER":                                    true,
	"IRC_SERVER_PASSWORD":                           true,
	"IRC_USE_TLS":                                   true,
	"KEENABLE_API_KEY":                              true,
	"KILOCODE_API_KEY":                              true,
	"KILOCODE_BASE_URL":                             true,
	"KIMI_API_KEY":                                  true,
	"KIMI_BASE_URL":                                 true,
	"KIMI_CN_API_KEY":                               true,
	"KIMI_CODING_API_KEY":                           true,
	"KREA_API_KEY":                                  true,
	"LINE_ALLOWED_GROUPS":                           true,
	"LINE_ALLOWED_ROOMS":                            true,
	"LINE_ALLOWED_USERS":                            true,
	"LINE_ALLOW_ALL_USERS":                          true,
	"LINE_CHANNEL_ACCESS_TOKEN":                     true,
	"LINE_CHANNEL_SECRET":                           true,
	"LINE_HOME_CHANNEL":                             true,
	"LINE_HOST":                                     true,
	"LINE_PORT":                                     true,
	"LINE_PUBLIC_URL":                               true,
	"LINE_SLOW_RESPONSE_THRESHOLD":                  true,
	"LLM_MODEL":                                     true,
	"LM_API_KEY":                                    true,
	"LM_BASE_URL":                                   true,
	"MATRIX_ACCESS_TOKEN":                           true,
	"MATRIX_ALLOWED_USERS":                          true,
	"MATRIX_ALLOW_ALL_USERS":                        true,
	"MATRIX_AUTO_THREAD":                            true,
	"MATRIX_DEVICE_ID":                              true,
	"MATRIX_DM_AUTO_THREAD":                         true,
	"MATRIX_FREE_RESPONSE_ROOMS":                    true,
	"MATRIX_HOMESERVER":                             true,
	"MATRIX_HOME_CHANNEL":                           true,
	"MATRIX_HOME_CHANNEL_NAME":                      true,
	"MATRIX_PASSWORD":                               true,
	"MATRIX_RECOVERY_KEY":                           true,
	"MATRIX_REQUIRE_MENTION":                        true,
	"MATRIX_USER_ID":                                true,
	"MATTERMOST_ALLOWED_CHANNELS":                   true,
	"MATTERMOST_ALLOWED_USERS":                      true,
	"MATTERMOST_ALLOW_ALL_USERS":                    true,
	"MATTERMOST_FREE_RESPONSE_CHANNELS":             true,
	"MATTERMOST_HOME_CHANNEL":                       true,
	"MATTERMOST_REPLY_MODE":                         true,
	"MATTERMOST_REQUIRE_MENTION":                    true,
	"MATTERMOST_TOKEN":                              true,
	"MATTERMOST_URL":                                true,
	"MEM0_API_KEY":                                  true,
	"META_API_KEY":                                  true,
	"META_BASE_URL":                                 true,
	"META_MODEL_API_KEY":                            true,
	"MINIMAX_API_KEY":                               true,
	"MINIMAX_BASE_URL":                              true,
	"MINIMAX_CN_API_KEY":                            true,
	"MINIMAX_CN_BASE_URL":                           true,
	"MISTRAL_API_KEY":                               true,
	"MODAL_TOKEN_ID":                                true,
	"MODAL_TOKEN_SECRET":                            true,
	"MODEL_API_KEY":                                 true,
	"MSGRAPH_CLIENT_SECRET":                         true,
	"MSGRAPH_WEBHOOK_CLIENT_STATE":                  true,
	"NEBIUS_API_KEY":                                true,
	"NEBIUS_BASE_URL":                               true,
	"NEBIUS_TOKEN_FACTORY_API_KEY":                  true,
	"NOUS_API_KEY":                                  true,
	"NOVITA_API_KEY":                                true,
	"NOVITA_BASE_URL":                               true,
	"NTFY_ALLOWED_USERS":                            true,
	"NTFY_ALLOW_ALL_USERS":                          true,
	"NTFY_HOME_CHANNEL":                             true,
	"NTFY_HOME_CHANNEL_NAME":                        true,
	"NTFY_MARKDOWN":                                 true,
	"NTFY_PUBLISH_TOPIC":                            true,
	"NTFY_SERVER_URL":                               true,
	"NTFY_TOKEN":                                    true,
	"NTFY_TOPIC":                                    true,
	"NVIDIA_API_KEY":                                true,
	"NVIDIA_BASE_URL":                               true,
	"OLLAMA_API_KEY":                                true,
	"OLLAMA_BASE_URL":                               true,
	"OPENAI_API_BASE":                               true,
	"OPENAI_API_KEY":                                true,
	"OPENAI_BASE_URL":                               true,
	"OPENAI_ORGANIZATION":                           true,
	"OPENAI_ORG_ID":                                 true,
	"OPENCODE_GO_API_KEY":                           true,
	"OPENCODE_GO_BASE_URL":                          true,
	"OPENCODE_ZEN_API_KEY":                          true,
	"OPENCODE_ZEN_BASE_URL":                         true,
	"OPENROUTER_API_KEY":                            true,
	"OPENVIKING_API_KEY":                            true,
	"OPENVIKING_ENDPOINT":                           true,
	"OP_SERVICE_ACCOUNT_TOKEN":                      true,
	"PARALLEL_API_KEY":                              true,
	"PERPLEXITY_API_KEY":                            true,
	"PHOTON_ALLOWED_USERS":                          true,
	"PHOTON_ALLOW_ALL_USERS":                        true,
	"PHOTON_DASHBOARD_HOST":                         true,
	"PHOTON_HOME_CHANNEL":                           true,
	"PHOTON_HOME_CHANNEL_NAME":                      true,
	"PHOTON_MARKDOWN":                               true,
	"PHOTON_MENTION_PATTERNS":                       true,
	"PHOTON_NODE_BIN":                               true,
	"PHOTON_PROJECT_ID":                             true,
	"PHOTON_PROJECT_SECRET":                         true,
	"PHOTON_REACTIONS":                              true,
	"PHOTON_READ_RECEIPTS":                          true,
	"PHOTON_REQUIRE_MENTION":                        true,
	"PHOTON_SIDECAR_AUTOSTART":                      true,
	"PHOTON_SIDECAR_PORT":                           true,
	"PHOTON_SIDECAR_TOKEN":                          true,
	"PHOTON_SPECTRUM_HOST":                          true,
	"PHOTON_TELEMETRY":                              true,
	"PORCUPINE_ACCESS_KEY":                          true,
	"QQBOT_HOME_CHANNEL":                            true,
	"QQBOT_HOME_CHANNEL_NAME":                       true,
	"QQBOT_HOME_CHANNEL_THREAD_ID":                  true,
	"QQ_ALLOWED_USERS":                              true,
	"QQ_ALLOW_ALL_USERS":                            true,
	"QQ_APP_ID":                                     true,
	"QQ_CLIENT_SECRET":                              true,
	"QQ_GROUP_ALLOWED_USERS":                        true,
	"QQ_MARKDOWN_SUPPORT":                           true,
	"QQ_PORTAL_HOST":                                true,
	"QQ_SANDBOX":                                    true,
	"QQ_STT_API_KEY":                                true,
	"QQ_STT_BASE_URL":                               true,
	"QQ_STT_MODEL":                                  true,
	"QWEN_API_KEY":                                  true,
	"RAMP_ROUTER_API_KEY":                           true,
	"RAMP_ROUTER_BASE_URL":                          true,
	"RETAINDB_API_KEY":                              true,
	"RETAINDB_BASE_URL":                             true,
	"ROUTER_API_KEY":                                true,
	"SEARXNG_URL":                                   true,
	"SIGNAL_ACCOUNT":                                true,
	"SIGNAL_ALLOWED_USERS":                          true,
	"SIGNAL_ALLOW_ALL_USERS":                        true,
	"SIGNAL_GROUP_ALLOWED_USERS":                    true,
	"SIGNAL_HOME_CHANNEL":                           true,
	"SIGNAL_HOME_CHANNEL_NAME":                      true,
	"SIGNAL_HTTP_URL":                               true,
	"SIGNAL_IGNORE_STORIES":                         true,
	"SIGNAL_REQUIRE_MENTION":                        true,
	"SIMPLEX_ALLOWED_USERS":                         true,
	"SIMPLEX_ALLOW_ALL_USERS":                       true,
	"SIMPLEX_AUTO_ACCEPT":                           true,
	"SIMPLEX_GROUP_ALLOWED":                         true,
	"SIMPLEX_HOME_CHANNEL":                          true,
	"SIMPLEX_HOME_CHANNEL_NAME":                     true,
	"SIMPLEX_WS_URL":                                true,
	"SLACK_ALLOWED_USERS":                           true,
	"SLACK_ALLOW_ALL_USERS":                         true,
	"SLACK_APP_TOKEN":                               true,
	"SLACK_BOT_TOKEN":                               true,
	"SLACK_HOME_CHANNEL":                            true,
	"SLACK_HOME_CHANNEL_NAME":                       true,
	"SLACK_THREAD_REQUIRE_MENTION":                  true,
	"SMS_ALLOWED_USERS":                             true,
	"SMS_HOME_CHANNEL":                              true,
	"STEPFUN_API_KEY":                               true,
	"STEPFUN_BASE_URL":                              true,
	"SUDO_PASSWORD":                                 true,
	"SUPERMEMORY_API_KEY":                           true,
	"TAVILY_API_KEY":                                true,
	"TEAMS_ALLOWED_USERS":                           true,
	"TEAMS_ALLOW_ALL_USERS":                         true,
	"TEAMS_CLIENT_ID":                               true,
	"TEAMS_CLIENT_SECRET":                           true,
	"TEAMS_GRAPH_ACCESS_TOKEN":                      true,
	"TEAMS_HOME_CHANNEL":                            true,
	"TEAMS_HOME_CHANNEL_NAME":                       true,
	"TEAMS_HOST":                                    true,
	"TEAMS_INCOMING_WEBHOOK_URL":                    true,
	"TEAMS_PORT":                                    true,
	"TEAMS_REQUIRE_MENTION":                         true,
	"TEAMS_TENANT_ID":                               true,
	"TELEGRAM_ALLOWED_USERS":                        true,
	"TELEGRAM_ALLOW_ALL_USERS":                      true,
	"TELEGRAM_BOT_TOKEN":                            true,
	"TELEGRAM_HOME_CHANNEL":                         true,
	"TELEGRAM_HOME_CHANNEL_NAME":                    true,
	"TELEGRAM_PROXY":                                true,
	"TELEGRAM_WEBHOOK_SECRET":                       true,
	"TOGETHER_API_KEY":                              true,
	"TOKENHUB_API_KEY":                              true,
	"TOKENHUB_BASE_URL":                             true,
	"TOKENPLAN_API_KEY":                             true,
	"TOKENPLAN_BASE_URL":                            true,
	"TOOL_GATEWAY_DOMAIN":                           true,
	"TOOL_GATEWAY_SCHEME":                           true,
	"TOOL_GATEWAY_URL":                              true,
	"TOOL_GATEWAY_USER_TOKEN":                       true,
	"TWILIO_ACCOUNT_SID":                            true,
	"TWILIO_AUTH_TOKEN":                             true,
	"TWILIO_PHONE_NUMBER":                           true,
	"UPSTAGE_API_KEY":                               true,
	"UPSTAGE_BASE_URL":                              true,
	"VERCEL_OIDC_TOKEN":                             true,
	"VERCEL_PROJECT_ID":                             true,
	"VERCEL_TEAM_ID":                                true,
	"VERCEL_TOKEN":                                  true,
	"VERTEX_CREDENTIALS_PATH":                       true,
	"VOICE_TOOLS_OPENAI_KEY":                        true,
	"WEBHOOK_ENABLED":                               true,
	"WEBHOOK_PORT":                                  true,
	"WEBHOOK_SECRET":                                true,
	"WECOM_ALLOWED_USERS":                           true,
	"WECOM_BOT_ID":                                  true,
	"WECOM_CALLBACK_AGENT_ID":                       true,
	"WECOM_CALLBACK_CORP_ID":                        true,
	"WECOM_CALLBACK_CORP_SECRET":                    true,
	"WECOM_CALLBACK_ENCODING_AES_KEY":               true,
	"WECOM_CALLBACK_TOKEN":                          true,
	"WECOM_HOME_CHANNEL":                            true,
	"WECOM_SECRET":                                  true,
	"WECOM_WEBSOCKET_URL":                           true,
	"WEIXIN_ACCOUNT_ID":                             true,
	"WEIXIN_ALLOWED_USERS":                          true,
	"WEIXIN_ALLOW_ALL_USERS":                        true,
	"WEIXIN_BASE_URL":                               true,
	"WEIXIN_CDN_BASE_URL":                           true,
	"WEIXIN_DM_POLICY":                              true,
	"WEIXIN_GROUP_ALLOWED_USERS":                    true,
	"WEIXIN_GROUP_POLICY":                           true,
	"WEIXIN_HOME_CHANNEL":                           true,
	"WEIXIN_HOME_CHANNEL_NAME":                      true,
	"WEIXIN_SPLIT_MULTILINE_MESSAGES":               true,
	"WEIXIN_TOKEN":                                  true,
	"WHATSAPP_ALLOWED_USERS":                        true,
	"WHATSAPP_ALLOW_ALL_USERS":                      true,
	"WHATSAPP_CLOUD_ACCESS_TOKEN":                   true,
	"WHATSAPP_CLOUD_ALLOWED_USERS":                  true,
	"WHATSAPP_CLOUD_ALLOW_ALL_USERS":                true,
	"WHATSAPP_CLOUD_API_VERSION":                    true,
	"WHATSAPP_CLOUD_APP_ID":                         true,
	"WHATSAPP_CLOUD_APP_SECRET":                     true,
	"WHATSAPP_CLOUD_DM_POLICY":                      true,
	"WHATSAPP_CLOUD_HOME_CHANNEL":                   true,
	"WHATSAPP_CLOUD_PHONE_NUMBER_ID":                true,
	"WHATSAPP_CLOUD_VERIFY_TOKEN":                   true,
	"WHATSAPP_CLOUD_WABA_ID":                        true,
	"WHATSAPP_CLOUD_WEBHOOK_HOST":                   true,
	"WHATSAPP_CLOUD_WEBHOOK_PATH":                   true,
	"WHATSAPP_CLOUD_WEBHOOK_PORT":                   true,
	"WHATSAPP_ENABLED":                              true,
	"WHATSAPP_HOME_CHANNEL":                         true,
	"WHATSAPP_HOME_CHANNEL_NAME":                    true,
	"WHATSAPP_MODE":                                 true,
	"XAI_API_KEY":                                   true,
	"XAI_BASE_URL":                                  true,
	"XIAOMI_API_KEY":                                true,
	"XIAOMI_BASE_URL":                               true,
	"YUANBAO_ALLOWED_USERS":                         true,
	"YUANBAO_ALLOW_ALL_USERS":                       true,
	"YUANBAO_API_DOMAIN":                            true,
	"YUANBAO_APP_ID":                                true,
	"YUANBAO_APP_KEY":                               true,
	"YUANBAO_APP_SECRET":                            true,
	"YUANBAO_BOT_ID":                                true,
	"YUANBAO_DM_ALLOW_FROM":                         true,
	"YUANBAO_DM_POLICY":                             true,
	"YUANBAO_GROUP_ALLOW_FROM":                      true,
	"YUANBAO_GROUP_POLICY":                          true,
	"YUANBAO_HOME_CHANNEL":                          true,
	"YUANBAO_HOME_CHANNEL_NAME":                     true,
	"YUANBAO_ROUTE_ENV":                             true,
	"YUANBAO_WS_URL":                                true,
	"ZAI_API_KEY":                                   true,
	"Z_AI_API_KEY":                                  true,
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

// Process-wide skill env_passthrough allowlist (tools/env_passthrough.py:32-84).
var (
	envPassthroughMu sync.RWMutex
	skillPassthrough = map[string]bool{}
)

// RegisterEnvPassthrough registers env var names requested by skills
// (`required_environment_variables`) into the process-wide passthrough allowlist,
// matching upstream tools/env_passthrough.py:68-95.
// Hermes-managed provider credentials and Hermes-internal secrets are refused
// (GHSA-rhgp-j443-p4rf); returns the refused names.
func RegisterEnvPassthrough(varNames []string) []string {
	var refused []string
	envPassthroughMu.Lock()
	defer envPassthroughMu.Unlock()
	for _, raw := range varNames {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if IsHermesProviderCredential(name) {
			refused = append(refused, name)
			continue
		}
		skillPassthrough[strings.ToUpper(name)] = true
	}
	return refused
}

// ClearEnvPassthrough clears the skill-registered passthrough allowlist
// (upstream tools/env_passthrough.py:192-197).
func ClearEnvPassthrough() {
	envPassthroughMu.Lock()
	skillPassthrough = map[string]bool{}
	envPassthroughMu.Unlock()
}

// IsEnvPassthrough mirrors upstream tools/env_passthrough.py:134-141:
// true iff varName was registered by a skill or listed in terminal.env_passthrough
// AND is NOT a Hermes-managed provider/internal credential.
func IsEnvPassthrough(varName string, configPassthrough []string) bool {
	upper := strings.ToUpper(strings.TrimSpace(varName))
	if upper == "" || IsHermesProviderCredential(upper) {
		return false
	}
	envPassthroughMu.RLock()
	inSkill := skillPassthrough[upper]
	envPassthroughMu.RUnlock()
	if inSkill {
		return true
	}
	for _, raw := range configPassthrough {
		if strings.ToUpper(strings.TrimSpace(raw)) == upper {
			return true
		}
	}
	return false
}

// IsHermesProviderCredential mirrors upstream tools/env_passthrough.py:46-65.
func IsHermesProviderCredential(name string) bool {
	return IsHermesInternalSecret(name) || IsProviderEnvBlocklisted(name)
}

// IsHermesInternalSecret mirrors upstream tools/environments/local_env_policy.py:397-418:
// dynamic Hermes-internal secrets stripped on every spawn path regardless of
// env_passthrough or _HERMES_FORCE_ unwrapping.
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

// ScrubChildEnvOptions configures optional extra-env and plugin-strip inputs
// for ScrubChildEnvWithOptions (matching upstream local.py:282-356).
type ScrubChildEnvOptions struct {
	EnvPassthrough []string          // terminal.env_passthrough from config.yaml
	PluginStrip    []string          // plugin-declared strip keys (case-insensitive)
	ExtraEnv       map[string]string // caller-supplied extras (unwraps _HERMES_FORCE_<NAME>)
}

// ScrubChildEnv filters an environment slice (KEY=VAL) for spawned child processes,
// matching upstream tools/environments/local.py:282-356 (`_filter_secret_env` +
// `_sanitize_subprocess_env`):
//  1. Drops `_HERMES_FORCE_*` in base environ (unwrap_force=false for base env).
//  2. Drops Hermes-internal dynamic secrets (`IsHermesInternalSecret`) and plugin-strip keys.
//  3. Drops blocklisted Hermes provider/tool/messaging/password env vars (`ProviderEnvBlocklist`),
//     with `CLAUDE_CODE_OAUTH_TOKEN` excluded (local_env_policy.py:118).
//  4. Drops active venv markers (`VIRTUAL_ENV`, `CONDA_PREFIX`, `PYTHONHOME`) and
//     supervised process identity vars (`NOTIFY_SOCKET`, `WATCHDOG_*`, `HERMES_LAUNCHD_LABEL`, etc.).
//  5. Passes all other user variables untouched (including user-owned credentials like
//     `NPM_TOKEN`, `MY_CUSTOM_API_KEY`, `SLACK_USER_TOKEN`, `LOCAL_LLM_API_KEY`).
func ScrubChildEnv(environ []string, envPassthrough []string) []string {
	return ScrubChildEnvWithOptions(environ, ScrubChildEnvOptions{
		EnvPassthrough: envPassthrough,
	})
}

// ScrubChildEnvWithOptions applies upstream `_filter_secret_env` over base environ
// (`unwrap_force=false`) and caller-supplied ExtraEnv (`unwrap_force=true`),
// unwrapping `_HERMES_FORCE_<NAME>` in ExtraEnv unless `<NAME>` is a Hermes-internal secret.
func ScrubChildEnvWithOptions(environ []string, opts ScrubChildEnvOptions) []string {
	pluginStrip := make(map[string]bool, len(opts.PluginStrip))
	for _, k := range opts.PluginStrip {
		if u := strings.ToUpper(strings.TrimSpace(k)); u != "" {
			pluginStrip[u] = true
		}
	}

	// Track key index in out (case-folded) so ExtraEnv overrides base entries cleanly.
	out := make([]string, 0, len(environ)+len(opts.ExtraEnv))
	idxByUpper := make(map[string]int, len(environ)+len(opts.ExtraEnv))
	setKV := func(k, v string) {
		u := strings.ToUpper(strings.TrimSpace(k))
		if u == "" {
			return
		}
		kv := k + "=" + v
		if idx, ok := idxByUpper[u]; ok {
			out[idx] = kv
		} else {
			idxByUpper[u] = len(out)
			out = append(out, kv)
		}
	}

	filterOne := func(k, v string, unwrapForce bool) {
		if strings.HasPrefix(k, HermesProviderEnvForcePrefix) {
			if !unwrapForce {
				return
			}
			unwrapped := strings.TrimPrefix(k, HermesProviderEnvForcePrefix)
			if unwrapped != "" && !IsHermesInternalSecret(unwrapped) {
				setKV(unwrapped, v)
			}
			return
		}
		upper := strings.ToUpper(strings.TrimSpace(k))
		if upper == "" || IsHermesInternalSecret(upper) || pluginStrip[upper] {
			return
		}
		if ActiveVenvMarkerVars[upper] || SupervisedProcessIdentityVars[upper] {
			return
		}
		passthrough := IsEnvPassthrough(k, opts.EnvPassthrough)
		if IsProviderEnvBlocklisted(upper) && !passthrough {
			return
		}
		setKV(k, v)
	}

	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		filterOne(k, v, false)
	}
	for k, v := range opts.ExtraEnv {
		filterOne(k, v, true)
	}
	return out
}

// MCPSafeEnvKeys mirrors upstream tools/mcp_tool_config.py:147 (`_SAFE_ENV_KEYS`).
// Case-sensitive baseline environment variables passed to stdio MCP subprocesses.
var MCPSafeEnvKeys = map[string]bool{
	"PATH":   true,
	"HOME":   true,
	"USER":   true,
	"LANG":   true,
	"LC_ALL": true,
	"TERM":   true,
	"SHELL":  true,
	"TMPDIR": true,
}

// MCPSafeEnvKeysCaseInsensitive mirrors upstream tools/mcp_tool_config.py:150-156
// (`_SAFE_ENV_KEYS_CASE_INSENSITIVE`): Windows process/location variables needed by
// launcher-style stdio MCP servers, matched case-insensitively on key.
var MCPSafeEnvKeysCaseInsensitive = map[string]bool{
	"ALLUSERSPROFILE":         true,
	"APPDATA":                 true,
	"COMMONPROGRAMFILES":      true,
	"COMMONPROGRAMFILES(X86)": true,
	"COMMONPROGRAMW6432":      true,
	"COMPUTERNAME":            true,
	"COMSPEC":                 true,
	"HOMEDRIVE":               true,
	"HOMEPATH":                true,
	"LOCALAPPDATA":            true,
	"NUMBER_OF_PROCESSORS":    true,
	"OS":                      true,
	"PATHEXT":                 true,
	"PROCESSOR_ARCHITECTURE":  true,
	"PROGRAMDATA":             true,
	"PROGRAMFILES":            true,
	"PROGRAMFILES(X86)":       true,
	"PROGRAMW6432":            true,
	"PUBLIC":                  true,
	"SYSTEMDRIVE":             true,
	"SYSTEMROOT":              true,
	"TEMP":                    true,
	"TMP":                     true,
	"USERDOMAIN":              true,
	"USERNAME":                true,
	"USERPROFILE":             true,
	"WINDIR":                  true,
}

// BuildMCPSafeEnv mirrors upstream tools/mcp_tool_config.py:199-244 (`_build_safe_env`):
// builds the filtered environment map for a stdio MCP subprocess so parent secrets
// (e.g. provider API keys) do not leak. It passes only:
//   - exact-match keys in MCPSafeEnvKeys (tools/mcp_tool_config.py:147,208)
//   - case-insensitive keys in MCPSafeEnvKeysCaseInsensitive (tools/mcp_tool_config.py:150-156,208)
//   - keys with prefix "XDG_" (tools/mcp_tool_config.py:208)
//   - HERMES_KANBAN_DB and HERMES_KANBAN_BOARD if present in parent env (tools/mcp_tool_config.py:222-224)
//   - HERMES_HOME pinned to hermesHome when non-empty (tools/mcp_tool_config.py:233-234)
//   - overlaid by userEnv, which takes precedence over baseline entries (tools/mcp_tool_config.py:235-242).
func BuildMCPSafeEnv(parentEnviron []string, hermesHome string, userEnv map[string]string) map[string]string {
	env := make(map[string]string, len(MCPSafeEnvKeys)+len(userEnv)+3)
	for _, kv := range parentEnviron {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		if MCPSafeEnvKeys[k] || MCPSafeEnvKeysCaseInsensitive[strings.ToUpper(k)] || strings.HasPrefix(k, "XDG_") {
			env[k] = v
			continue
		}
		if k == "HERMES_KANBAN_DB" || k == "HERMES_KANBAN_BOARD" {
			env[k] = v
		}
	}
	if h := strings.TrimSpace(hermesHome); h != "" {
		env["HERMES_HOME"] = h
	}
	for k, v := range userEnv {
		if k != "" {
			env[k] = v
		}
	}
	return env
}

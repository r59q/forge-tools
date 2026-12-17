#!/bin/sh
set -eu

# Reject competing credentials, overrides, proxies, service tokens and other clients' MCP env.
test -z "${OPENAI_API_KEY:-}${ANTHROPIC_API_KEY:-}${GOOGLE_API_KEY:-}"
test -z "${AGY_ADC_AUTH:-}${AGY_LLM_GATEWAY_URL:-}${AGY_LLM_GATEWAY_API_KEY:-}${GOOGLE_APPLICATION_CREDENTIALS:-}${CLOUD_CODE_URL:-}"
test -z "${HTTPS_PROXY:-}${https_proxy:-}${HTTP_PROXY:-}${http_proxy:-}${ALL_PROXY:-}${all_proxy:-}"
test -z "${FORGE_AGENTS_TOKEN:-}${FORGE_AGENTS_CHECKOUTS_TOKEN:-}"
test -z "${MCP_TOOL_TIMEOUT:-}${FORGE_AGENTS_CODEX_MCP_TOKEN:-}"
test -z "${FORGE_AGENTS_GEMINI_MCP_URL:-}${FORGE_AGENTS_GEMINI_MCP_TOKEN:-}${FORGE_AGENTS_GEMINI_MCP_TIMEOUT:-}"

# Verify pinned agy key-mode environment and private session home.
test "$GOOGLE_GEMINI_BASE_URL" = https://generativelanguage.googleapis.com
test "$AGY_CLI_DISABLE_AUTO_UPDATE" = 1
test "$AGY_CLI_FORCE_FILE_TOKEN_STORAGE" = 1
case "$HOME" in */credentials/*/session-*) ;; *) exit 2 ;; esac
settings="$HOME/.gemini/antigravity-cli/settings.json"
test -f "$settings"
grep -q '"modelProvider":"gemini"' "$settings"
for oauth in antigravity-oauth-token antigravity-oauth-token-unified antigravity-oauth-token-unified-session; do
  test ! -e "$HOME/.gemini/antigravity-cli/$oauth"
done

# Verify headless flags, per-turn settings and scoped MCP configuration.
test "$1 $2 $3 $4 $5" = "--input-format text --output-format stream-json --disable-slash-commands"
shift 5
run_settings=""
run_dir=""
conv=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --settings) run_settings="$2"; shift 2 ;;
    --add-dir) run_dir="$2"; shift 2 ;;
    --conversation) conv="$2"; shift 2 ;;
    --model|--effort|--mode) shift 2 ;;
    --dangerously-skip-permissions) shift ;;
    *) exit 2 ;;
  esac
done
test -f "$run_settings"
mcp_config="$run_dir/.agents/mcp_config.json"
test -f "$mcp_config"
test ! -e "$PWD/.agents"
test ! -e "$PWD/settings.json"

for tool in ask_user spawn_agent list_agents send_message wait_agents stop_agent; do
  grep -q "mcp(forge-agents/$tool)" "$run_settings"
  grep -q "\"$tool\"" "$mcp_config"
done
grep -q "read_file($run_dir)" "$run_settings"
grep -q '"serverUrl":"http://127.0.0.1:[0-9]*/mcp"' "$mcp_config"
grep -q '"Authorization":"Bearer [^"]*"' "$mcp_config"
if grep -q 'approve' "$run_settings" || grep -q 'approve' "$mcp_config"; then
  exit 2
fi

case "$GEMINI_API_KEY" in
  agy-synthetic-competing-env) label=environment ;;
  agy-synthetic-saved) label=saved ;;
  agy-synthetic-replacement) label=replacement ;;
  *) exit 2 ;;
esac

# Verify resumed turns receive the prior conversation ID and keep session history.
conv_dir="$HOME/.gemini/antigravity-cli/conversations"
conv_file="$conv_dir/selected"
if [ -n "$conv" ]; then
  test "$conv" = selected
  test -f "$conv_file"
fi
mkdir -p "$conv_dir"
printf '%s\n' "$label" >> "$conv_file"

cat >/dev/null
printf '%s %s\n' "$GEMINI_API_KEY" "$HOME" >&2
echo '{"event":"init","conversation_id":"selected"}'
printf '{"event":"step_update","step_update":{"conversation_id":"selected","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"%s %s %s","usage":{"input_tokens":10,"output_tokens":5,"cache_read_tokens":2}}}\n' "$label" "$GEMINI_API_KEY" "$HOME"
printf '{"event":"result","result":{"conversation_id":"selected","status":"SUCCESS","response":"%s %s %s","num_turns":1}}\n' "$label" "$GEMINI_API_KEY" "$HOME"

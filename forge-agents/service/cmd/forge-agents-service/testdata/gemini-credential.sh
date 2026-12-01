#!/bin/sh
set -eu

test -z "${OPENAI_API_KEY:-}${ANTHROPIC_API_KEY:-}${GOOGLE_API_KEY:-}${GOOGLE_GENAI_USE_VERTEXAI:-}${GOOGLE_GENAI_USE_GCA:-}"
test -z "${FORGE_AGENTS_TOKEN:-}${FORGE_AGENTS_CHECKOUTS_TOKEN:-}"
case "$HOME" in */credentials/*/session-*) ;; *) exit 2 ;; esac
test "$GEMINI_CLI_HOME" = "$HOME"
test "$GOOGLE_GEMINI_BASE_URL" = https://generativelanguage.googleapis.com
test "$GEMINI_API_KEY_AUTH_MECHANISM" = x-goog-api-key
test "$NO_BROWSER" = true
test "$1 $2 $3" = "--output-format stream-json --approval-mode"
test "$GEMINI_CLI_SYSTEM_SETTINGS_PATH" = /etc/hosts
case "$FORGE_AGENTS_GEMINI_MCP_URL" in http://127.0.0.1:*/mcp) ;; *) exit 2 ;; esac
test -n "$FORGE_AGENTS_GEMINI_MCP_TOKEN"
test "$FORGE_AGENTS_GEMINI_MCP_TIMEOUT" -gt 0
case "$GEMINI_API_KEY" in
  gemini-synthetic-competing-env) label=environment ;;
  gemini-synthetic-saved)
    test -f "$HOME/.gemini/oauth_creds.json"
    label=saved ;;
  *) exit 2 ;;
esac
cat >/dev/null
echo "$GEMINI_API_KEY" >&2
echo '{"type":"init","session_id":"selected"}'
printf '{"type":"message","role":"assistant","content":"%s %s"}\n' "$label" "$GEMINI_API_KEY"
echo '{"type":"result","status":"success"}'

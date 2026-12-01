#!/bin/sh
set -eu

test -z "${OPENAI_API_KEY:-}${CLAUDE_CODE_OAUTH_TOKEN:-}${ANTHROPIC_AUTH_TOKEN:-}${ANTHROPIC_BASE_URL:-}"
test -z "${FORGE_AGENTS_TOKEN:-}${FORGE_AGENTS_CHECKOUTS_TOKEN:-}"
if [ "$*" = "auth login --help" ]; then
  test -z "${ANTHROPIC_API_KEY:-}"
  echo '--claudeai'
  exit
fi
test "$1" = --setting-sources
test -z "$2"
shift 2
if [ "$1" = --bare ]; then
  case "$HOME" in */credentials/*/session-*) ;; *) exit 2 ;; esac
  test -z "${CLAUDE_CONFIG_DIR:-}"
  secret=${ANTHROPIC_API_KEY:?}
  case "$secret" in
    competing-client) label=environment ;;
    claude-synthetic-saved) label=saved ;;
    claude-synthetic-replacement) label=replacement ;;
    *) exit 2 ;;
  esac
else
  test "$1" = --settings
  test "$2" = '{"forceLoginMethod":"claudeai"}'
  shift 2
  test -z "${ANTHROPIC_API_KEY:-}"
  case "$CLAUDE_CONFIG_DIR" in "$HOME"/login-*) ;; *) exit 2 ;; esac
  method=none
  if [ -f "$CLAUDE_CONFIG_DIR/test-method" ]; then method=$(cat "$CLAUDE_CONFIG_DIR/test-method"); fi
  if [ "$*" = "auth status --json" ]; then
    echo synthetic-private-diagnostic >&2
    expiry=null
    if [ "$method" = expired ]; then method=claude.ai; expiry='"2000-01-01T00:00:00Z"'; fi
    if [ "$method" = none ]; then logged=false; else logged=true; fi
    printf '{"authMethod":"%s","loggedIn":%s,"apiProvider":"firstParty","configDirectory":"%s","loginExpiresAt":%s,"email":"synthetic-private-diagnostic"}\n' "$method" "$logged" "$CLAUDE_CONFIG_DIR" "$expiry"
    [ "$logged" = true ]
    exit
  fi
  test "$method" = claude.ai
  echo "sk-ant-oat01-synthetic-native-secret sk-ant-ort01-synthetic-native-refresh" >&2
  secret=$HOME
  label=account
fi
cat >/dev/null
echo "$secret" >&2
printf '{"type":"assistant","session_id":"selected","message":{"content":[{"type":"text","text":"%s %s"}]}}\n' "$label" "$secret"
echo '{"type":"result","subtype":"success","session_id":"selected","result":"ok"}'

#!/bin/sh
set -eu

test "$HOME" = "$CODEX_HOME"
test -z "${ANTHROPIC_API_KEY:-}${CODEX_ACCESS_TOKEN:-}${FORGE_AGENTS_TOKEN:-}${FORGE_AGENTS_CHECKOUTS_TOKEN:-}"
case " $* " in
  *" login --help "*)
    test -z "${OPENAI_API_KEY:-}${CODEX_API_KEY:-}"
    echo '    --device-auth'
    exit
    ;;
  *' forced_login_method="chatgpt" '*' cli_auth_credentials_store="file" '*)
    test -z "${OPENAI_API_KEY:-}${CODEX_API_KEY:-}"
    if [ "$PWD" = "$HOME" ]; then
      case " $* " in
        *" login status "*)
          if [ -f "$HOME/auth.json" ]; then echo 'Logged in using ChatGPT' >&2; exit; fi
          exit 1
          ;;
        *" login --device-auth "*) ;;
        *) exit 2 ;;
      esac
      if [ -f "$0.device" ] && [ "$(cat "$0.device")" = unsupported ]; then
        echo 'device code login is not enabled for this Codex server.' >&2
        exit 1
      fi
      echo 'synthetic-private-diagnostic' >&2
      printf '%s\n' '   https://auth.openai.com/codex/device'
      printf '2. Enter this one-time code \033[90m(expires in 15 minutes)\033[0m\n'
      printf '   \033[94mABCD-EFGH\033[0m\n'
      while [ ! -s "$0.device" ]; do sleep 0.02; done
      case "$(cat "$0.device")" in
        complete)
          umask 077
          echo '{"auth_mode":"chatgpt","tokens":{"access_token":"synthetic-native-secret","refresh_token":"synthetic-native-refresh","id_token":"synthetic-native-id"}}' > "$HOME/auth.json"
          exit
          ;;
        expired) echo 'device auth timed out after 15 minutes' >&2 ;;
        *) echo 'device auth failed with status 400 Bad Request' >&2 ;;
      esac
      exit 1
    fi
    case "$HOME" in */credentials/*/account-*) ;; *) exit 1 ;; esac
    test -f "$HOME/auth.json"
    secret='synthetic-native-secret synthetic-native-refresh synthetic-native-id'
    label=account
    ;;
  *' forced_login_method="api" '*' cli_auth_credentials_store="ephemeral" '*)
    case "$HOME" in */credentials/*/session-*) ;; *) exit 1 ;; esac
    test ! -f "$HOME/auth.json"
    secret=${CODEX_API_KEY:?}
    test "$OPENAI_API_KEY" = "$secret"
    case "$secret" in
      codex-synthetic-replacement) label=replacement ;;
      codex-synthetic-saved) label=saved ;;
      client-credential) label=environment ;;
      *) exit 2 ;;
    esac
    ;;
  *) exit 2 ;;
esac
test ! -e "$PWD/auth.json"
cat >/dev/null
echo "$secret" >&2
printf '%s\n' '{"type":"thread.started","thread_id":"selected"}' '{"type":"turn.started"}'
printf '{"type":"item.completed","item":{"id":"item","type":"agent_message","text":"%s %s"}}\n' "$label" "$secret"
echo '{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}'

#!/bin/sh
set -eu

client=${0##*/}
case "$1" in
  check)
    if [ "$SOURCE" = account ]; then
      if [ -f "$HOME/login" ]; then echo ready; else echo needs_setup; fi
    elif [ "$KEY" = "$client-synthetic-saved" ] || [ "$KEY" = "$client-synthetic-replacement" ] || [ "$KEY" = client-credential ]; then
      echo ready
    else
      echo "invalid $KEY" >&2
      exit 1
    fi
    ;;
  start)
    echo pending > "$HOME/phase"
    echo pending
    ;;
  poll)
    phase=denied
    if [ -f "$HOME/phase" ]; then phase=$(cat "$HOME/phase"); fi
    if [ "$phase" = pending ]; then
      if [ "$client" = claude ]; then
        phase=expired
      else
        phase=completed
        echo synthetic-native-secret > "$HOME/login"
      fi
      echo "$phase" > "$HOME/phase"
    fi
    echo "$phase"
    ;;
  cancel|sign_out)
    rm -f "$HOME/login"
    echo cancelled > "$HOME/phase"
    echo cancelled
    ;;
  *)
    cat >/dev/null
    if [ -f "$HOME/login" ]; then
      test -z "${OPENAI_API_KEY:-}"
      secret=$(cat "$HOME/login")
      label=account
    else
      secret=${OPENAI_API_KEY:?}
      case "$secret" in
        codex-synthetic-replacement) label=replacement ;;
        codex-synthetic-saved) label=saved ;;
        client-credential) label=environment ;;
        *) exit 2 ;;
      esac
    fi
    echo "$secret" >&2
    printf '%s\n' '{"type":"thread.started","thread_id":"selected"}' '{"type":"turn.started"}'
    printf '{"type":"item.completed","item":{"id":"item","type":"agent_message","text":"%s %s"}}\n' "$label" "$secret"
    echo '{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}'
    ;;
esac

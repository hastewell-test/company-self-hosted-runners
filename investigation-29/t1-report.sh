#!/usr/bin/env bash
# investigation test 29: prints what the session saw. It prints chosen fields only.
echo "REPORT conclusion=[${CONCLUSION:-}]"
p="${RUNNER_TEMP:-/tmp}/inv29-t1-probe.txt"
if [ -f "$p" ]; then cat "$p"; else echo "REPORT no probe file"; fi
f="${EXECUTION_FILE:-}"
if [ -n "$f" ] && [ -f "$f" ]; then
  jq -c '.[] | select(.type=="system" and .subtype=="init") | {event:"init", model, permissionMode, claude_code_version, cwd, tools:(.tools|length), mcp_servers:[.mcp_servers[]? | {name,status}], plugins:[.plugins[]?.name]}' "$f"
  jq -c '.[] | select(.type=="assistant") | .message.content[]? | select(.type=="tool_use") | {event:"tool_use", name, command:(.input.command // null)}' "$f"
  jq -c '.[] | select(.type=="result") | {event:"result", subtype, is_error, num_turns, duration_ms, total_cost_usd, result:(.result // null | tostring | .[0:200])}' "$f"
else
  echo "REPORT no execution file"
fi

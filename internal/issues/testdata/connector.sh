#!/bin/sh
set -eu
for op in "$@"; do :; done
req="$(cat)"
if [ -n "${CAPTURE_DIR:-}" ]; then
  printf '%s' "$req" > "$CAPTURE_DIR/$op.json"
  env > "$CAPTURE_DIR/$op.env"
  printf '%s\n' "$@" > "$CAPTURE_DIR/$op.args"
fi
mode="${MODE:-ok}"
case "$mode" in
  hang)
    sleep 30 &
    wait
    ;;
  flood)
    head -c 9000000 /dev/zero | tr '\0' 'x'
    exit 0
    ;;
  crash)
    echo "warming up" >&2
    echo "tracker token expired" >&2
    exit 3
    ;;
  refuse)
    printf '{"error":"scope NOPE does not exist"}'
    exit 1
    ;;
  future)
    printf '{"protocol":2,"name":"tracker","capabilities":["list","get"]}'
    exit 0
    ;;
esac
case "$op" in
  describe)
    cat <<'EOF'
{"protocol":1,"name":"tracker","display_name":"Tracker \u001b[2J","id_pattern":"T-[0-9]+","capabilities":["list","get","state","scope"]}
EOF
    ;;
  list)
    cat <<'EOF'
{"issues":[
  {"id":"T-1","title":"\u001b]52;c;aGFjaw==\u0007Red \u001b[31mtitle\u001b[0m","state":"open","author":"ana","created":"1d ago","labels":["bug","\u202eevil"],"url":"https://tracker.example/T-1","source":"github","project":"other"},
  {"id":"--exec=boom","title":"flag-like id"},
  {"id":"T-2","title":"script url","url":"javascript:alert(1)"},
  {"id":"T-3","title":"multi\nline\ttitle","url":"file:///etc/passwd"}
]}
EOF
    ;;
  get)
    cat <<'EOF'
{"issue":{"id":"T-1","title":"Red title","state":"open","author":"ana","created":"1d ago","body":"Steps:\n1. run \u001b[31mit\u001b[0m\n\u0000done","comments":[{"author":"bo","created":"2h ago","body":"seen"}]}}
EOF
    ;;
  state)
    printf '{"closed":true}'
    ;;
  scope)
    printf '{"scope":"PROJ"}'
    ;;
  *)
    printf '{"error":"unknown operation"}'
    exit 1
    ;;
esac

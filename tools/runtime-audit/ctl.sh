#!/bin/sh
# 运行时审计用测试实例启停器。部署到 <测试根>/run/ctl.sh，根目录由脚本位置反推，
# 不写死个人路径（仓库要公开分发）。
BASE=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
PIDF=$BASE/run/verify.pid
BIN=$BASE/bin/verify

case "$1" in
start)
  cd "$BASE" || exit 1
  if [ -f "$PIDF" ] && kill -0 "$(cat $PIDF)" 2>/dev/null; then echo already-running; exit 0; fi
  setsid "$BIN" -data "$BASE/data" -addr :18899 -app-dest /usr/bin >> "$BASE/logs/stdout.log" 2>&1 < /dev/null &
  echo $! > "$PIDF"
  sleep 2
  echo "started $(cat $PIDF)"
  ;;
stop)
  if [ -f "$PIDF" ]; then
    P=$(cat $PIDF)
    kill "$P" 2>/dev/null
    i=0
    while kill -0 "$P" 2>/dev/null; do i=$((i+1)); [ $i -gt 10 ] && { kill -9 "$P" 2>/dev/null; break; }; sleep 1; done
    rm -f "$PIDF"
    echo stopped
  else
    echo not-running
  fi
  ;;
kill9)
  if [ -f "$PIDF" ]; then kill -9 "$(cat $PIDF)" 2>/dev/null; rm -f "$PIDF"; echo killed9; else echo not-running; fi
  ;;
status)
  if [ -f "$PIDF" ] && kill -0 "$(cat $PIDF)" 2>/dev/null; then echo "running $(cat $PIDF)"; else echo stopped; fi
  ;;
esac

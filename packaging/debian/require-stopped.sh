#!/bin/sh
set -eu
case "${1:-}" in
  install|upgrade|remove|deconfigure) ;;
  *) exit 0 ;;
esac
# A package operation never kills processes or edits a user's settings.
for process in /proc/[0-9]*/exe; do
  executable=$(readlink "$process" 2>/dev/null) || continue
  case "$executable" in
    */vpn-router-daemon|*/vpn-router-daemon\ \(deleted\)|/usr/lib/router-box/router-box|/usr/lib/router-box/router-box\ \(deleted\)|/usr/lib/router-box/sing-box|/usr/lib/router-box/sing-box\ \(deleted\)|/usr/lib/router-box/vpn-router-netclean)
      echo "Router BOX запущен. Закройте приложение и остановите его демон перед установкой, обновлением или удалением пакета." >&2
      exit 1
      ;;
  esac
done

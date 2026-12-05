#!/bin/sh
set -eu
# Only event names and a numeric duration: no addresses, names or credentials.
case "$1" in
bound|renew|deconfig|nak|leasefail)
  lease_s=${lease:-0}
  case "$lease_s" in ''|*[!0-9]*) lease_s=0;; esac
  [ "${#lease_s}" -le 10 ] || lease_s=0
  printf 'encore dhcp: event=%s lease_s=%s\n' "$1" "$lease_s"
  ;;
esac
case "$1" in
deconfig)
  [ ! -f /run/encore/native-ab ] || rm -f /run/encore/dhcp-ready
  ifconfig "$interface" 0.0.0.0;;
bound|renew)
  [ ! -f /run/encore/native-ab ] || rm -f /run/encore/dhcp-ready
  ifconfig "$interface" "$ip" netmask "$subnet"
  while route del default dev "$interface" 2>/dev/null; do :; done
  [ -z "${router:-}" ] || route add default gw "${router%% *}" dev "$interface"
  : > /etc/resolv.conf
  for server in ${dns:-}; do echo "nameserver $server" >> /etc/resolv.conf; done
  # udhcpc runs the hook as its child. Only report a lease after the
  # requested address, routes (if supplied) and resolvers were installed.
  [ ! -f /run/encore/native-ab ] || printf '%s\n' "$PPID" > /run/encore/dhcp-ready
  ;;
esac

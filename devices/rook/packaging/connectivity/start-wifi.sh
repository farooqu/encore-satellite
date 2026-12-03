#!/bin/sh
# Run in the Rook bench initramfs after brcmfmac has created the interface.
set -eu

if [ "$#" -ne 3 ]; then
    echo "usage: $0 INTERFACE WPA_SUPPLICANT_CONFIG FACTORY_ADDRESS_FILE" >&2
    exit 2
fi
case "$1" in ''|*[!a-zA-Z0-9_.-]*|.|..) exit 2 ;; esac
dev=/sys/class/net/$1/device
case "$(readlink -f "$dev")" in
    */11270000.usb/*) ;;
    *) echo 'Interface is not on the Rook WLAN host' >&2; exit 1 ;;
esac
test "$(basename "$(readlink -f "$dev/driver")")" = brcmfmac
test -r "$2"
IFS= read -r address < "$3"
printf '%s\n' "$address" | grep -Eq '^([0-9a-f]{2}:){5}[0-9a-f]{2}$'
ip link set dev "$1" down
ip link set dev "$1" address "$address"
exec wpa_supplicant -Dnl80211 -i "$1" -c "$2"

#!/bin/sh
# Offline kernel.org-based Rook kernel build. Does not access a device.
set -eu

if [ "$#" -ne 2 ]; then
    echo "usage: $0 LINUX_SOURCE.tar.xz OUTPUT_DIRECTORY" >&2
    exit 2
fi

recipe=$(dirname -- "$(realpath -- "$0")")
test "$(aarch64-linux-gnu-gcc -dumpfullversion)" = 14.2.0 || {
    echo 'Rook build requires AArch64 GCC 14.2.0' >&2; exit 1;
}

mkdir -p -- "$(dirname -- "$2")"
mkdir -- "$2"
output=$(realpath -- "$2")
src=$output/src out=$output/out
mkdir "$out"
python3 "$recipe/../../../platforms/linux/mt8163/source.py" prepare "$1" "$src" \
    "$recipe/mt8163-musb-fixed-mode.patch"
config=$recipe/rook.fragment

export ARCH=arm64 CROSS_COMPILE=aarch64-linux-gnu-
export KBUILD_BUILD_USER=encore KBUILD_BUILD_HOST=rook KBUILD_BUILD_VERSION=1 TZ=UTC LC_ALL=C
export KBUILD_BUILD_TIMESTAMP='Sat Nov 8 15:30:01 UTC 2025'
make -C "$src" O="$out" KCONFIG_ALLCONFIG="$config" allnoconfig
while IFS= read -r option; do
    case "$option" in
        CONFIG_*=n) if grep -Eq "^${option%=n}=[ym]$" "$out/.config"; then echo "Unexpected: $option" >&2; exit 1; fi ;;
        CONFIG_*) if ! grep -Fxq "$option" "$out/.config"; then echo "Lost: $option" >&2; exit 1; fi ;;
    esac
done < "$config"
make -C "$src" O="$out" -j"${JOBS:-2}" Image
version=$(make -s -C "$src" O="$out" kernelversion)
test "$(cat "$out/include/config/kernel.release")" = "$version-encore-rook"

# Physical key GPIOs are reversed on EVT. Preserve the vendor DT order.
for revision in evt hvt; do
    case "$revision" in evt) up=50 down=37 ;; hvt) up=37 down=50 ;; esac
    aarch64-linux-gnu-gcc -E -P -x assembler-with-cpp -nostdinc -undef -D__DTS__ \
        "-DROOK_REVISION=\"$revision\"" "-DROOK_VOLUME_UP=$up" "-DROOK_VOLUME_DOWN=$down" \
        -I "$src/include" -I "$src/arch/arm/boot/dts" "$recipe/rook.dts" > "$out/rook-$revision.dts"
    # LK fixes up /memory by path; that node intentionally has no unit address.
    dtc -Wno-unit_address_vs_reg -I dts -O dtb -o "$output/rook-$revision.dtb" "$out/rook-$revision.dts"
done
gzip -n -9 -c "$out/arch/arm64/boot/Image" > "$output/Image.gz-dtb"
cat "$output/rook-evt.dtb" "$output/rook-hvt.dtb" >> "$output/Image.gz-dtb"
cp "$out/.config" "$output/effective.config"
sha256sum "$output/Image.gz-dtb" "$output/effective.config"

#!/bin/sh
# Fetch only source inputs. arm64_probe.py verifies both the Amazon archive and the FPGA member.
set -eu

recipe=$(dirname -- "$(realpath -- "$0")")
python3 "$recipe/../../../platforms/linux/mt8163/source.py" fetch "$1/linux-source.tar.gz"
archive=$1/Echo_Dot_src-6.5.7.1-20251024.tar.bz2
if [ ! -f "$archive" ]; then
    curl -fsSL --retry 3 -o "$archive.part" \
        https://fireos-audio-src.s3.amazonaws.com/dMUQiRDxI3hFuRDaF0WTumrp71/Echo_Dot_src-6.5.7.1-20251024.tar.bz2
    mv "$archive.part" "$archive"
fi

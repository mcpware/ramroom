#!/usr/bin/env bash
# Invoke through ramd run --mem 6500M --label rr-evidence.
set -eu
cd "$(dirname "$0")"
binary=$(realpath "$1")
packages=$(python3 -c 'import pathlib,numpy;print(pathlib.Path(numpy.__file__).resolve().parents[1])')
for pair in $(seq -w 1 10); do
    order="F K"
    if (( 10#$pair % 2 == 0 )); then order="K F"; fi
    for arm in $order; do
        prefix="records/$pair-$arm"
        if compgen -G "$prefix*/agents.json" >/dev/null; then continue; fi
        out=$prefix
        while [[ -d "$out" ]]; do out="$out-retry"; done
        mkdir "$out"
        systemd-run --quiet --user --scope --slice=agents.slice --unit="rr-evidence-$pair-$arm-$$" \
          -p MemoryMax=6G -p MemoryHigh=5120M -p MemorySwapMax=0 \
          bwrap --unshare-pid --unshare-user --unshare-net --die-with-parent \
          --ro-bind /usr /usr --symlink usr/lib /lib --symlink usr/lib64 /lib64 \
          --symlink usr/bin /bin --ro-bind /sys/fs/cgroup /sys/fs/cgroup \
          --proc /proc --dev /dev --tmpfs /tmp --dir /home/test \
          --ro-bind "$binary" /ramroom --ro-bind "$PWD/collect.py" /collect.py \
          --ro-bind "$packages/numpy" /deps/numpy --ro-bind "$packages/numpy.libs" /deps/numpy.libs \
          --bind "$PWD/$out" /records --chdir /tmp --clearenv \
          --setenv PYTHONPATH /deps --setenv HOME /home/test --setenv PATH /usr/bin:/bin --setenv OPENBLAS_NUM_THREADS 1 \
          --setenv RAMROOM_STATE_DIR /tmp/state --setenv RAMROOM_CONFIG /tmp/config \
          --setenv RAMROOM_NO_SYSTEMD 1 --setenv RAMROOM_NO_AUTOSTART 1 \
          /usr/bin/timeout 300 /usr/bin/python3 /collect.py "$arm" >"$out/launch.log" 2>&1
        echo "completed $out"
    done
done

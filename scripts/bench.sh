#!/usr/bin/env bash
# Benchmark script for Yarkar. Reports binary size and cold start time, and
# process memory when a measurement tool is available.
#
# Usage: scripts/bench.sh [path-to-yarkar-binary]
# Default binary path: ./bin/yarkar
set -euo pipefail

BIN="${1:-./bin/yarkar}"
RUNS="${YARKAR_BENCH_RUNS:-20}"

if [ ! -x "$BIN" ]; then
  echo "binary not found or not executable: $BIN" >&2
  echo "build it first: go build -o bin/yarkar ./cmd/yarkar" >&2
  exit 1
fi

size_bytes="$(wc -c < "$BIN" | tr -d ' ')"
size_mb="$(awk -v b="$size_bytes" 'BEGIN { printf "%.2f", b / 1048576 }')"
echo "binary: $BIN"
echo "binary_size_bytes: $size_bytes"
echo "binary_size_mb: $size_mb"

# Cold start: time to run `yarkar --version` and exit. Python's perf_counter
# gives accurate spawn timing. Without Python, fall back to bash EPOCHREALTIME
# or date +%s%N, which include some shell overhead.
PYBIN=""
if command -v python3 >/dev/null 2>&1; then
  PYBIN=python3
elif command -v python >/dev/null 2>&1; then
  PYBIN=python
fi
if [ -n "$PYBIN" ]; then
  "$PYBIN" - "$BIN" "$RUNS" <<'PY'
import statistics
import subprocess
import sys
import time

binary = sys.argv[1]
runs = int(sys.argv[2])
times = []
for _ in range(runs):
    start = time.perf_counter()
    subprocess.run([binary, "--version"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=True)
    times.append((time.perf_counter() - start) * 1000)
print("cold_start_timer: python")
print("cold_start_runs: %d" % runs)
print("cold_start_avg_ms: %.2f" % (sum(times) / len(times)))
print("cold_start_min_ms: %.2f" % min(times))
print("cold_start_median_ms: %.2f" % statistics.median(times))
PY
else
  now_s() {
    if [ -n "${EPOCHREALTIME:-}" ]; then
      echo "$EPOCHREALTIME"
    else
      date +%s.%N
    fi
  }
  total=0
  min=""
  for _ in $(seq 1 "$RUNS"); do
    start="$(now_s)"
    "$BIN" --version >/dev/null
    end="$(now_s)"
    ms="$(awk -v s="$start" -v e="$end" 'BEGIN { printf "%.2f", (e - s) * 1000 }')"
    total="$(awk -v t="$total" -v m="$ms" 'BEGIN { printf "%.2f", t + m }')"
    if [ -z "$min" ] || awk -v m="$ms" -v min="$min" 'BEGIN { exit !(m < min) }'; then
      min="$ms"
    fi
  done
  avg="$(awk -v t="$total" -v n="$RUNS" 'BEGIN { printf "%.2f", t / n }')"
  echo "cold_start_timer: bash (includes shell overhead)"
  echo "cold_start_runs: $RUNS"
  echo "cold_start_avg_ms: $avg"
  echo "cold_start_min_ms: $min"
fi

# Memory: peak RSS of a `--version` run is an upper bound only. Idle RSS for
# the core process is measured once server mode exists (M2).
mem_line=""
if [ -x /usr/bin/time ]; then
  tmp_time="$(mktemp)"
  if /usr/bin/time -v "$BIN" --version >/dev/null 2>"$tmp_time"; then :; fi
  mem_line="$(grep -i 'Maximum resident set size' "$tmp_time" 2>/dev/null | sed 's/^[[:space:]]*//' || true)"
  rm -f "$tmp_time"
fi
if [ -n "$mem_line" ]; then
  echo "peak_rss_upper_bound_version_run: $mem_line"
else
  echo "peak_rss_upper_bound_version_run: unavailable (needs GNU /usr/bin/time)"
fi
echo "idle_rss: not applicable in M1 (server mode arrives in M2)"

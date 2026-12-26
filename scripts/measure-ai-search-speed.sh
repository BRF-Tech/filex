#!/usr/bin/env bash
# How long a search by meaning takes, and how much memory it needs, with 20,000
# and 50,000 files in the index (internal/aisearch, TestMeasureSearch). About a
# minute once the test is compiled, and 500 MB of temporary disk.
#
#   scripts/measure-ai-search-speed.sh [sizes]     default: 20000,50000
#
# Needs Go; run it in a container of your own with the limits you want to
# measure under.
set -euo pipefail
cd "$(dirname "$0")/../backend"
export FILEX_MEASURE_AI_FILES="${1:-20000,50000}"
exec go test ./internal/aisearch/ -run '^TestMeasureSearch$' -count=1 -v -timeout 10m

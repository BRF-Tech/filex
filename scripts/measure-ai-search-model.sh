#!/usr/bin/env bash
# Are the two thresholds of the search by meaning right for a real model?
# Sixteen questions in Turkish and English over sixteen short files, asked of
# bge-m3 on Ollama, CPU only (internal/aisearch, TestMeasureModel): the right
# file must be among the first three.
#
#   scripts/measure-ai-search-model.sh [model]     default: bge-m3
#
# Needs Docker; Go is taken from its image when it is not installed. The model
# (about 1.2 GB) is downloaded once, into the
# volume filex-measure-ollama, which stays for the next run:
#   docker volume rm filex-measure-ollama filex-measure-go
# The Ollama container has limits of its own and is removed at the end.
# OLLAMA_IMAGE, OLLAMA_CPUS and OLLAMA_MEMORY change what it runs with.
set -euo pipefail
cd "$(dirname "$0")/../backend"
model="${1:-bge-m3}"
image="${OLLAMA_IMAGE:-ollama/ollama:latest}"
name="filex-measure-ollama-$$"

cleanup() { docker rm -f "$name-go" "$name" >/dev/null 2>&1 || true; }
trap cleanup EXIT INT TERM

docker run -d --name "$name" \
  --cpus "${OLLAMA_CPUS:-4}" --memory "${OLLAMA_MEMORY:-4g}" --memory-swap "${OLLAMA_MEMORY:-4g}" \
  --ulimit core=0 -e CUDA_VISIBLE_DEVICES=-1 \
  -v filex-measure-ollama:/root/.ollama -p 127.0.0.1::11434 "$image" >/dev/null
address="http://$(docker port "$name" 11434/tcp | head -n 1)"

ready=""
for _ in $(seq 1 60); do
  if docker exec "$name" ollama list >/dev/null 2>&1; then ready=1; break; fi
  sleep 1
done
[ -n "$ready" ] || { echo "Ollama did not start:"; docker logs --tail 20 "$name"; exit 1; }

if ! docker exec "$name" ollama show "$model" >/dev/null 2>&1; then
  timeout 900 docker exec "$name" ollama pull "$model"
fi
run=(go test ./internal/aisearch/ -run '^TestMeasureModel$' -count=1 -v -timeout 9m)
if command -v go >/dev/null; then
  FILEX_MEASURE_OLLAMA="$address" FILEX_MEASURE_MODEL="$model" timeout 900 "${run[@]}"
else
  # No Go here: in its image, on the model server's own network.
  timeout 900 docker run --rm --name "$name-go" --network "container:$name" \
    --cpus "${OLLAMA_CPUS:-4}" --memory 4g --memory-swap 4g --ulimit core=0 \
    -v "$PWD:/src:ro" -w /src -v filex-measure-go:/go -e GOCACHE=/go/cache \
    -e FILEX_MEASURE_OLLAMA=http://127.0.0.1:11434 -e FILEX_MEASURE_MODEL="$model" \
    "${GO_IMAGE:-golang:1.26}" "${run[@]}"
fi

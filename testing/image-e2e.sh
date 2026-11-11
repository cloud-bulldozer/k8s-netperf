#!/usr/bin/env bash
# Runs k8s-netperf on a kind cluster with a benchmark image built from this tree and checks the MSS
# it records: above 0 for TCP_STREAM, left out for UDP_STREAM.
# Usage: image-e2e.sh <repo:tag already loaded with kind load> [kind node, default kind-control-plane]
set -euo pipefail
IMAGE=${1:?image}
NODE=${2:-kind-control-plane}
RUNTIME=${CONTAINER_RUNTIME:-docker}
ROOT=$(cd "$(dirname "$0")/.." && pwd)
BIN=${K8S_NETPERF:-$ROOT/bin/$(go env GOARCH)/k8s-netperf}

# kind load registers only the tag; a digest reference makes k8s-netperf use IfNotPresent, so the
# pods run this image instead of pulling one.
digest=$("$RUNTIME" exec "$NODE" ctr -n k8s.io images ls | awk -v ref="$IMAGE" '$1 == ref {print $3}')
[[ -n "$digest" ]] || { echo "$IMAGE is not loaded on $NODE"; exit 1; }
pinned="${IMAGE%:*}@$digest"
"$RUNTIME" exec "$NODE" ctr -n k8s.io images tag --force "$IMAGE" "$pinned" >/dev/null

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
"$BIN" --local --json --image "$pinned" --config "$ROOT/testing/image-e2e.yml"

result=$(ls result-*.json)
jq -r '.[] | "\(.profile): minTransportMSS=\(.minTransportMSS // "absent") requestedPodImage=\(.requestedPodImage)"' "$result"
jq -e --arg image "$pinned" '
  ([.[] | select(.profile == "TCP_STREAM")] | length == 1 and all(.minTransportMSS > 0 and .requestedPodImage == $image))
  and ([.[] | select(.profile == "UDP_STREAM")] | length == 1 and all((has("minTransportMSS") | not) and .requestedPodImage == $image))
' "$result" >/dev/null || { echo "FAIL: want minTransportMSS > 0 for TCP_STREAM and absent for UDP_STREAM, both with $pinned"; exit 1; }
echo "PASS"

#!/usr/bin/env bash
#
# inject-falco-alert.sh — post a synthetic Falco alert to the runtime sink.
#
# Usage:
#   inject-falco-alert.sh suspicious-outbound [POD_NAME] [NAMESPACE]
#   inject-falco-alert.sh privilege-escalation [POD_NAME] [NAMESPACE]
#
# This exists so the demo can run on a plain kind cluster without a real
# Falco install. In production, Falco itself posts identical payloads to
# http://runtime-sink:8081/falco.

set -euo pipefail

SINK_URL="${SINK_URL:-http://localhost:8081/falco}"
KIND="${1:-suspicious-outbound}"
POD_NAME="${2:-}"
NAMESPACE="${3:-mas-demo}"

if [[ -z "$POD_NAME" ]]; then
  # Pick the first pod in the namespace that matches the scenario label.
  scenario_num="1"
  case "$KIND" in
    suspicious-outbound)     scenario_num="1" ;;
    vulnerable-image)        scenario_num="2" ;;
    privilege-escalation)    scenario_num="3" ;;
  esac
  POD_NAME=$(kubectl -n "$NAMESPACE" get pods -l "mas.mirea.ru/scenario=$scenario_num" \
             -o jsonpath='{.items[0].metadata.name}')
fi

now=$(date -u +"%Y-%m-%dT%H:%M:%SZ")

case "$KIND" in
  suspicious-outbound)
    rule="Unexpected outbound connection destination"
    priority="Warning"
    output="Outbound connection to example.invalid from (pod=$POD_NAME ns=$NAMESPACE)"
    ;;
  privilege-escalation)
    rule="Non sudo setuid"
    priority="Critical"
    output="setuid system call called in container (pod=$POD_NAME ns=$NAMESPACE)"
    ;;
  vulnerable-image)
    rule="VulnerableImage CVE detected"
    priority="Error"
    output="Image scan reported CVE-2018-16843 in nginx:1.14.0 (pod=$POD_NAME ns=$NAMESPACE)"
    ;;
  *)
    echo "unknown scenario: $KIND" >&2
    exit 2
    ;;
esac

curl -sS -X POST "$SINK_URL" \
  -H "Content-Type: application/json" \
  -d @- <<JSON
{
  "time": "$now",
  "rule": "$rule",
  "priority": "$priority",
  "output": "$output",
  "output_fields": {
    "k8s.ns.name": "$NAMESPACE",
    "k8s.pod.name": "$POD_NAME",
    "container.name": "app"
  }
}
JSON
echo ""
echo "injected: $KIND -> $NAMESPACE/$POD_NAME"

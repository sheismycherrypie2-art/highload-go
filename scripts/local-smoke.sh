#!/usr/bin/env bash
set -euo pipefail
BASE="${BASE_URL:-http://127.0.0.1:8080}"
curl -fsS "$BASE/healthz"; echo
curl -fsS "$BASE/readyz"; echo
curl -fsS -X POST "$BASE/metrics" -H 'Content-Type: application/json' -d "{\"timestamp\":\"$(date -u +%FT%TZ)\",\"cpu\":40,\"rps\":1000}"; echo
curl -si "$BASE/analyze"; echo
curl -si "$BASE/analyze?cache=off"; echo
curl -fsS "$BASE/metrics" | grep -E '^service_(events_total|http_requests_total|anomalies_total|ready_events_total|cache_requests_total)'

#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p evidence/k8s bin
go build -o bin/loadtest ./cmd/loadtest
# Forward the ingress controller, not the application service:
# port-forward service/go-service pins traffic to one chosen pod.
kubectl -n ingress-nginx port-forward --address 127.0.0.1 svc/ingress-nginx-controller 18080:80 >evidence/k8s/port-forward.log 2>&1 &
PF=$!
trap 'kill "$PF" "${WATCH:-}" 2>/dev/null || true' EXIT
for _ in {1..30}; do
  if curl -fsS -H 'Host: highload.local' http://127.0.0.1:18080/metrics >evidence/k8s/metrics-before.txt; then break; fi
  sleep 1
done
{
  date -Is
  kubectl get nodes -o wide
  kubectl -n highload get pods,svc,ingress,hpa -o wide
  kubectl -n monitoring get pods
} | tee evidence/k8s/before.txt
(
  while true; do
    date -Is
    kubectl -n highload get hpa,deploy,pods
    kubectl -n highload top pods || true
    sleep 5
  done
) >evidence/k8s/scaling.log 2>&1 &
WATCH=$!
bin/loadtest -url http://127.0.0.1:18080 -host highload.local -rps 500 -duration 300s -out evidence/k8s/load-500.json | tee evidence/k8s/load-500.txt
bin/loadtest -url http://127.0.0.1:18080 -host highload.local -rps 1200 -duration 120s -out evidence/k8s/load-1200.json | tee evidence/k8s/load-1200.txt
kubectl -n highload describe hpa go-service | tee evidence/k8s/hpa-describe.txt
kubectl -n highload get events --sort-by=.lastTimestamp | tee evidence/k8s/events.txt
kubectl -n highload logs -l app=go-service --prefix --tail=100 | tee evidence/k8s/app-logs.txt
kubectl -n highload get deploy,pods,hpa -o wide | tee evidence/k8s/after.txt
# Capture both cache and bypass at the same offered rate, only after writes stop.
bin/loadtest -url http://127.0.0.1:18080 -host highload.local -mode cache -rps 500 -duration 15s -out evidence/k8s/cache.json
bin/loadtest -url http://127.0.0.1:18080 -host highload.local -mode bypass -rps 500 -duration 15s -out evidence/k8s/bypass.json

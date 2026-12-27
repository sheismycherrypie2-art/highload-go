#!/usr/bin/env bash
# Run only against your own disposable local/lab cluster. No cloud changes.
set -euo pipefail
cd "$(dirname "$0")/.."
echo "Current context: $(kubectl config current-context)"
kubectl create namespace highload --dry-run=client -o yaml | kubectl apply -f -
kubectl create namespace monitoring --dry-run=client -o yaml | kubectl apply -f -
helm repo add prometheus-community https://prometheus-community.github.io/helm-charts --force-update
helm repo add grafana-community https://grafana-community.github.io/helm-charts --force-update
if [ "${REDIS_MODE:-helm}" = fallback ]; then
  # The fallback requires no Redis Helm release in this namespace.
  if helm status redis -n highload >/dev/null 2>&1; then
    echo "Redis release already exists; choose one Redis installation only"; exit 1
  fi
  if ! kubectl -n highload get secret redis >/dev/null 2>&1; then
    pw="$(openssl rand -hex 24)"
    kubectl -n highload create secret generic redis --from-literal=redis-password="$pw"
    unset pw
  fi
  kubectl apply -f k8s/redis-fallback.yaml
  kubectl -n highload rollout status deployment/redis-master --timeout=180s
else
  helm upgrade --install redis oci://registry-1.docker.io/bitnamicharts/redis --version 28.3.20 -n highload -f k8s/redis-values.yaml --wait --timeout 5m
fi
kubectl apply -k k8s
kubectl -n highload rollout status deployment/go-service --timeout=180s
helm upgrade --install prometheus prometheus-community/prometheus --version 31.3.1 -n monitoring -f monitoring/prometheus-values.yaml --wait --timeout 5m
kubectl -n monitoring create configmap highload-dashboards --from-file=dashboards --dry-run=client -o yaml | kubectl apply -f -
kubectl -n monitoring label configmap highload-dashboards grafana_dashboard=1 --overwrite
helm upgrade --install grafana grafana-community/grafana --version 15.7.0 -n monitoring -f monitoring/grafana-values.yaml --wait --timeout 5m
kubectl -n highload get pods,svc,ingress,hpa
kubectl -n monitoring get pods,svc
kubectl get apiservice v1beta1.metrics.k8s.io

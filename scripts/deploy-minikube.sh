#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
for t in docker minikube helm kubectl; do command -v "$t" >/dev/null || { echo "Install $t first"; exit 1; }; done
minikube start --cpus=2 --memory=4096 --driver=docker
minikube addons enable metrics-server
# Archived since March 2026: only for isolated coursework.
minikube addons enable ingress
kubectl config use-context minikube
docker build -t go-service:1.0.0 .
docker image inspect go-service:1.0.0 --format '{{.Size}} bytes'
minikube image load go-service:1.0.0
bash scripts/install-stack.sh

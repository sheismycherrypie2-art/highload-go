# Highload Go

Сервис потоковых метрик на Go с Redis, rolling average (50 событий), детекцией аномалий по |z-score| > 2, Prometheus, Grafana и автомасштабированием в Kubernetes.

## Запуск в Minikube

Требования: Go 1.22+, Docker, Minikube, kubectl, Helm.

Для нового учебного кластера:

```bash
go mod download
go test -race -v ./...
bash scripts/deploy-minikube.sh
kubectl -n highload get pods,svc,ingress,hpa
```

Скрипт собирает образ, загружает его в Minikube и устанавливает Redis, Go-сервис, Prometheus и Grafana. Redis устанавливается через OCI-чарт Bitnami. Ingress NGINX используется в изолированном учебном стенде.

Если кластер уже содержит мониторинг, не переустанавливайте существующие Helm-релизы: настройте сбор метрик Go Pods и импортируйте дашборды отдельно.

## API

| Метод | Путь | Назначение |
|---|---|---|
| POST | /metrics | Приём JSON: timestamp, cpu, rps |
| GET | /analyze | Результат статистического анализа |
| GET | /analyze?cache=off | Анализ без кэша |
| GET | /metrics | Метрики Prometheus |

В отдельном терминале:

```bash
kubectl -n ingress-nginx port-forward svc/ingress-nginx-controller 18080:80
```

```bash
curl -fsS http://localhost:18080/metrics \
  -H 'Host: highload.local' -H 'Content-Type: application/json' \
  -d "{\"timestamp\":\"$(date -u +%FT%TZ)\",\"cpu\":45,\"rps\":1000}"
curl -i http://localhost:18080/analyze -H 'Host: highload.local'
```

## Мониторинг и тестирование

В отдельных терминалах:

```bash
kubectl -n monitoring port-forward svc/prometheus-server 19090:80
kubectl -n monitoring port-forward svc/grafana 13000:80
kubectl -n highload get hpa -w
```

Prometheus: http://localhost:19090. Grafana: http://localhost:13000. Три дашборда: Traffic and latency, Analytics and cache, CPU and scaling. HPA: CPU 70%, 2–5 реплик. Оповещение HighAnomalyRate: более 5 аномалий за минуту.

Перед запуском нагрузочного скрипта остановите ручной port-forward порта 18080:

```bash
bash scripts/k8s-load.sh
```

## Результаты испытаний в Minikube

| Проверка | Результат |
|---|---|
| 500 RPS, 300 с | 150 000 успешных запросов, p95 2,69 мс |
| 1200 RPS, 120 с | 1199,97 RPS, 144 000 успешных запросов, p95 3,14 мс |
| Ошибки и dropped | 0 в обоих тестах |
| Точность детекции / FPR | 96,62% / 3,41% |
| HPA | 2 → 3 → 5 реплик |
| Образ Go (disk usage) | 9,92 MB |
| Снижение средней latency с кэшем | 8,01% в Minikube |

## Структура

- `*.go`, `cmd/`, `tests/` — сервис, аналитика, тесты и генератор.
- `Dockerfile`, `k8s/` — контейнеризация и манифесты Kubernetes.
- `monitoring/`, `dashboards/` — конфигурация мониторинга.
- `scripts/` — запуск и нагрузочное тестирование.
- `evidence/k8s/` — логи и скриншоты испытаний.

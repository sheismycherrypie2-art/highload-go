"""Optional Locust closed-loop load. Tune users and observe actual RPS."""
from locust import HttpUser, task, constant_throughput
from datetime import datetime, timezone
import random
import os

class IngestUser(HttpUser):
    wait_time = constant_throughput(10)
    @task
    def ingest(self):
        rps = 1000 + random.gauss(0, 20)
        if random.random() < 0.01:
            rps += 250
        self.client.post("/metrics", json={
            "timestamp": datetime.now(timezone.utc).isoformat(),
            "cpu": 50 + random.uniform(-5, 5),
            "rps": rps
        }, name="POST /metrics", headers={"Host": os.environ["INGRESS_HOST"]} if "INGRESS_HOST" in os.environ else None)

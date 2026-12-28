# Kubernetes manifests (minimal production shape)

These manifests describe how the six skeleton services map onto Kubernetes.
They are intentionally minimal and are **not** exercised by the local test
suite (no cluster is required to run the walking skeleton).

## Prerequisites

1. Build and load (or push) the two images:
   ```bash
   docker build -f infra/docker/python.Dockerfile -t rag-platform-python:local .
   docker build -f infra/docker/go.Dockerfile -t rag-platform-go:local .
   ```
2. Deploy Qdrant in the `rag-platform` namespace (Helm chart or operator) and
   expose it as the `qdrant` Service on port `6333`, or point `QDRANT_URL` at a
   managed Qdrant cluster.
3. Apply the manifests:
   ```bash
   kubectl apply -k infra/k8s
   kubectl -n rag-platform port-forward svc/gateway 8080:8080
   ```

## Layout

| File | Resources |
| :--- | :--- |
| `namespace.yaml` | `rag-platform` namespace |
| `python.yaml` | `ml-api` (2 replicas), `ingestion-api` + `ingestion-data` PVC |
| `serving.yaml` | `retrieval` (2 replicas), `orchestrator` (2 replicas), `gateway` (2 replicas) |
| `control.yaml` | `control-api` (1 replica) + `control-state` PVC |
| `kustomization.yaml` | Aggregates the above |

## Deliberate skeleton gaps

- Every pod exposes `/healthz` (probes) and `/metrics` (Prometheus text), but
  no `ServiceMonitor` or scrape config ships with the skeleton.
- `control-api` and `ingestion-api` are single-writer because control state is
  a JSON file and the document registry is a local JSON file. Scaling them
  horizontally requires the Postgres/metadata migration described in
  `IMPLEMENTATION.md`.
- Environment values such as `INDEX_GEN`, `QDRANT_URL`, and model versions are
  inlined into the Deployments for clarity; production uses a ConfigMap/Helm
  values or the release-manifest rollout flow.
- Qdrant, Postgres, Valkey, MinIO, and the OTel collector are external
  dependencies and are not templated here.

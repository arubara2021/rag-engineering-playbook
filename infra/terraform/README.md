# Terraform notes (intentionally not implemented yet)

The walking skeleton runs locally with `scripts/dev.ps1` or Docker Compose and
does not provision cloud infrastructure. This directory records the intended
Terraform layout so the production deployment path is not a blank page.

## Target topology

| Concern | AWS reference | GCP reference | Notes |
| :--- | :--- | :--- | :--- |
| Network | VPC, private subnets, NAT | VPC + Cloud NAT | No public ingress on data stores |
| Kubernetes | EKS managed node groups | GKE Standard | Separate node pools for ML/GPU and serving |
| Vector index | Qdrant Cloud (or self-managed on NVMe nodes) | Qdrant Cloud | Tenant-payload indexes: `tenant_id`, `document_id` |
| Metadata / control state | RDS PostgreSQL | Cloud SQL | Replaces `state.json` and registry files |
| Cache | ElastiCache Valkey | Memorystore for Valkey | Replaces the in-process gateway TTL cache |
| Object storage | S3 | GCS | Raw uploads, normalized text, snapshots |
| Model serving | GPU nodes / managed endpoint | GPU nodes / Vertex | Replaces deterministic fakes in `ml/src/rag_ml` |
| Secrets | Secrets Manager + IRSA | Secret Manager + Workload Identity | No credentials in manifests |
| Observability | Managed Prometheus + OTLP collector | Cloud Monitoring + OTLP collector | Collector config lives in `infra/observability/` |

## Suggested module layout

```text
infra/terraform/
├── README.md
├── modules/
│   ├── network/        # VPC, subnets, NAT, flow logs
│   ├── kubernetes/     # cluster, node pools, IRSA / workload identity
│   ├── data-stores/    # Postgres, Valkey, object storage, Qdrant
│   └── observability/  # collector, dashboards, alerts
└── envs/
    ├── staging/        # small cluster, single-region
    └── production/     # multi-AZ, autoscaling node pools
```

## Constraints carried over from the architecture

1. **Tenant isolation:** every Qdrant collection indexes `tenant_id` as a
   keyword payload with `is_tenant: true`; any managed vector store must
   support the same filtered-search guarantee.
2. **Immutable releases:** `control-api` release manifests carry a version set
   and signature; infrastructure changes that alter embedding or reranker
   models must create a new manifest and bump `INDEX_GEN`.
3. **Rollback budget:** cache invalidation on release depends on `INDEX_GEN`
   propagation to the gateway, so no Terraform resource may pin a stale
   `INDEX_GEN` across deploys.
4. **No state in pods:** control state, document registry, and uploads belong
   in managed services, not in PVCs, once the skeleton is promoted beyond a
   single replica.

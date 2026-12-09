# Image submission and cluster capacity API

The Go Lambda supports image submission at `GET /bootstrap?url=...` and
cluster capacity reporting at `GET /clusters/capacity`.

## Cluster capacity report

Illustrative demo data only, not Nutanix's real roadmap.

```sh
curl https://<api-id>.execute-api.<region>.amazonaws.com/Prod/clusters/capacity
```

Example response (`200 OK`, `application/json`):

```json
{
  "clusters": [
    {
      "cluster_id": "ai-cluster",
      "cluster_name": "AI workloads",
      "cpu_total": 64,
      "cpu_used": 32,
      "memory_total": 274877906944,
      "memory_used": 137438953472,
      "storage_total": 10995116277760,
      "storage_used": 2748779069440,
      "gpu_total": 8,
      "gpu_used": 3,
      "cpu_utilization_percent": 50,
      "memory_utilization_percent": 50,
      "storage_utilization_percent": 25,
      "gpu_utilization_percent": 37.5
    },
    {
      "cluster_id": "cpu-cluster",
      "cluster_name": "General workloads",
      "cpu_total": 32,
      "cpu_used": 8,
      "memory_total": 137438953472,
      "memory_used": 68719476736,
      "storage_total": 5497558138880,
      "storage_used": 1099511627776,
      "gpu_total": 0,
      "gpu_used": 0,
      "cpu_utilization_percent": 25,
      "memory_utilization_percent": 50,
      "storage_utilization_percent": 20,
      "gpu_utilization_percent": 0
    }
  ]
}
```

CPU values are cores; memory and storage values are bytes. GPU values are device
counts (not GPU memory or device-level compute activity). Each utilization
percentage is `used / total * 100`, with zero for zero capacity. GPU fields are
always included, including zero values for clusters without GPUs. An empty
inventory returns `{"clusters":[]}`.

### Telemetry configuration

This repository originally contained only image submission, with no cluster
telemetry integration. The capacity route reads an HTTP(S) telemetry service via
`CLUSTER_TELEMETRY_URL`. Set the SAM `ClusterTelemetryURL` parameter when deploying:

```sh
sam deploy --parameter-overrides ClusterTelemetryURL=https://telemetry.example.com/clusters
```

The telemetry service must return `200 OK` with a JSON object containing a
`clusters` array. Each entry supplies `cluster_id`, `cluster_name`, `cpu_total`,
`cpu_used`, `memory_total`, `memory_used`, `storage_total`, `storage_used`, and
optionally `gpu_total` and `gpu_used`. Its format is the report example above
without the computed `*_utilization_percent` fields. Missing GPU counts default
to zero, so older telemetry sources and GPU-less clusters remain supported.
All counts must be nonnegative and used counts must not exceed total capacity.

Telemetry requests have a three-second timeout and honor request cancellation.
A failed read, malformed payload or invalid counts returns `502` with
`{"message":"cluster telemetry is unavailable or invalid"}`; it does not return
misleading zero usage or a partial report. An unset telemetry URL returns `503`
with `{"message":"cluster telemetry is not configured"}`. Image submission is
unaffected. The OpenAPI contract is in `api.yaml`.

## Development

From the `submitImage` directory:

```sh
go test ./...
go vet ./...
```

The tests use local HTTP servers and require no live telemetry service or AWS
credentials. Build the deployment with `make build` (requires the AWS SAM CLI).

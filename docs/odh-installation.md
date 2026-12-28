# ODH Installation Guide

Deploy LLM Batch Gateway through the ODH platform on OpenShift.

For upgrades, read the [Async Dispatch and Core Storage Migration](async-default-migration.md) guide first. It covers the removal of synchronous dispatch (an existing synchronous deployment must be drained and re-deployed as async), the separate PostgreSQL migration for Batch Gateway metadata, and the transport choice for async queues.

## Architecture

```
opendatahub-operator (platform orchestrator)
  → ai-gateway-operator (module operator)
    → llm-d-batch-gateway-operator (sub-module operator)
      → operands: apiserver, processor, gc
```

1. **User** creates a DataScienceCluster CR with `aigateway.managementState: Managed` and `aigateway.batchGateway.managementState: Managed`
2. **ODH operator** renders ai-gateway-operator's kustomize manifests and deploys it (Deployment, RBAC, CRD) into the applications namespace
3. **ODH operator** creates an AIGateway CR with the batch gateway config projected from DSC
4. **ai-gateway-operator** reconciles the AIGateway CR and deploys llm-d-batch-gateway-operator (Deployment, RBAC, CRD)
5. **User** creates an LLMBatchGateway CR in a workload namespace with database, storage, and inference gateway config
6. **llm-d-batch-gateway-operator** reconciles the LLMBatchGateway CR and deploys the operands: API server, request processor, and garbage collector

## Prerequisites

- OpenShift cluster with ODH operator installed
- `oc` / `kubectl` CLI connected to the cluster
- `helm` (for installing PostgreSQL and optional Valkey test dependencies)
- `kubectl` (for installing the SeaweedFS test dependency)
- External dependencies for LLMBatchGateway: PostgreSQL and S3-compatible storage. Async dispatch needs a Redis-protocol server such as Valkey for the default sorted-set transport, or PostgreSQL for the experimental SQL transport.

## Installation

### Step 1: Create DSCI and DSC with Batch Gateway enabled

```bash
# DSCInitialization
oc apply -f - <<'EOF'
apiVersion: dscinitialization.opendatahub.io/v2
kind: DSCInitialization
metadata:
  name: default-dsci
spec:
  applicationsNamespace: opendatahub
  monitoring:
    managementState: Removed
    namespace: opendatahub
  trustedCABundle:
    managementState: Removed
EOF

# DataScienceCluster with aigateway + batchGateway enabled
oc apply -f - <<'EOF'
apiVersion: datasciencecluster.opendatahub.io/v2
kind: DataScienceCluster
metadata:
  name: default-dsc
spec:
  components:
    aigateway:
      managementState: Managed
      batchGateway:
        managementState: Managed
EOF
```

Check AI Gateway status:

```bash
$ oc get deployments -n opendatahub
NAME                           READY   UP-TO-DATE   AVAILABLE   AGE
ai-gateway-operator            1/1     1            1           2m
llm-d-batch-gateway-operator   1/1     1            1           90s

$ oc get aigateway
NAME                READY   REASON   VERSION
default-aigateway   True             0.0.0-dev

$ oc get aigateway default-aigateway -o yaml
apiVersion: components.platform.opendatahub.io/v1alpha1
kind: AIGateway
metadata:
  name: default-aigateway
  labels:
    platform.opendatahub.io/part-of: datasciencecluster
  ownerReferences:
  - apiVersion: datasciencecluster.opendatahub.io/v2
    kind: DataScienceCluster
    name: default-dsc
spec:
  batchGateway:
    managementState: Managed
status:
  conditions:
  - status: "True"
    type: Ready
  - status: "True"
    type: ProvisioningSucceeded
  - status: "True"
    type: DeploymentsAvailable
  phase: Ready
```

### Step 2: Set up external dependencies

LLMBatchGateway requires PostgreSQL and S3-compatible storage. Async dispatch
uses the Redis sorted-set transport with Valkey, or PostgreSQL SQL queues. Use
the provided script:

```bash
export NAMESPACE=batch-api
export SEAWEEDFS_ACCESS_KEY="batch-gateway-$(openssl rand -hex 16)"
export SEAWEEDFS_SECRET_KEY="$(openssl rand -hex 32)"
INSTALL_VALKEY=true bash hack/setup-prereqs.sh
```

The helper installs Valkey from the official chart at version `1.0.0`, which
pins the Valkey image to `9.1.3`. The Secret key remains `redis-url` because
the async transport uses the Redis protocol.

Use unique values for `SEAWEEDFS_ACCESS_KEY` and `SEAWEEDFS_SECRET_KEY`. The
setup script requires both values and stores the secret key in
`batch-gateway-secrets`. For production, use credentials from a managed Secret
and do not use the local SeaweedFS setup script.


This creates the `$NAMESPACE` namespace and installs:
- PostgreSQL (`postgresql.$NAMESPACE.svc.cluster.local:5432`)
- SeaweedFS S3 (`seaweedfs.$NAMESPACE.svc.cluster.local:8333`, bucket: `batch-gateway`)
- Valkey (`redis.$NAMESPACE.svc.cluster.local:6379`; its Redis-protocol URL is added to the `redis-url` key in `batch-gateway-secrets`)
- `batch-gateway-secrets` Secret

For production, replace PostgreSQL and S3 with your own endpoints, plus a
Redis-compatible server such as Redis or Valkey when you use the Redis async
transport. For the SQL async transport, ensure the
referenced Secret contains `postgresql-url` and configure
`spec.processor.asyncConfig.sql`.

For a TLS PostgreSQL endpoint, include `sslmode=require`, `sslmode=verify-ca` or `sslmode=verify-full` in `postgresql-url`.
Do not omit `sslmode` or use `prefer` or `allow`: those modes can fall back to plaintext.
Use `sslmode=disable` only for an intentional local plaintext database. Batch Gateway and Async Processor clients default to TLS 1.3.
This is a breaking change from the previous TLS 1.2 default; see the [upgrade guide](async-default-migration.md#outbound-tls-compatibility-is-a-breaking-change)
for the TLS 1.2 compatibility fields.

#### Google Cloud Storage

Set exactly one of `spec.fileStorage.s3`, `spec.fileStorage.gcs`, or
`spec.fileStorage.fs`. For GCS, use:

```yaml
spec:
  fileStorage:
    gcs:
      bucket: batch-files
      prefix: batch/
      autoCreateBucket: false
      verifyBucketOnStart: true
```

GCS uses Application Default Credentials or GKE Workload Identity. Do not put a
GCS service-account key in the `LLMBatchGateway` CR or its Secret.

For Workload Identity, bind the Google service account to the Kubernetes
ServiceAccounts used by the API server, processor, and garbage collector, then
annotate those three ServiceAccounts with
`iam.gke.io/gcp-service-account: GSA_EMAIL`. The operator creates them after
the `LLMBatchGateway` CR is applied.

Grant the Google service account these permissions on the bucket:
`storage.objects.create`, `storage.objects.get`, `storage.objects.delete`, and
`storage.objects.list`. Use an IAM condition to limit `storage.objects.list` to
object names that begin with the configured prefix. Use:
`resource.name.startsWith('projects/_/buckets/<bucket>/objects/<prefix>') || api.getAttribute('storage.googleapis.com/objectListPrefix', '').startsWith('<prefix>')`.
With
`verifyBucketOnStart: true`, also grant `storage.buckets.get`. If
`autoCreateBucket: true`, set `spec.fileStorage.gcs.projectId` to the Google
Cloud project that will own the bucket, keep `verifyBucketOnStart: true`, and
grant `storage.buckets.create`.

#### Signed GCS audio media

This setup is supported by the component pins in this branch. Older operator
releases that pin a batch-gateway chart without per-model `provider` or an
llm-d-async image without `gcs_file_multipart` do not provide it.

For `/v1/audio/transcriptions` and `/v1/audio/translations`, add the endpoints to `spec.extraEndpoints`
and put a signed GCS V4 HTTPS URL in the batch input line's `body.file`. The processor checks the URL's
required V4 fields, signature format, expiry, and host against `gcsSignedURLHosts`, then moves it to
`gcs_uri` before dispatch. llm-d-async's `gcs_file_multipart` transform downloads the object and sends
the audio bytes to the model server.

```yaml
spec:
  extraEndpoints:
  - /v1/audio/transcriptions
  - /v1/audio/translations
  processor:
    modelGateways:
      whisper:
        inferencePoolName: whisper-pool
        provider: whisper-file
    asyncConfig:
      gcsSignedURLHosts:
      - storage.googleapis.com
      transformConfig:
        requestTransforms:
        - name: gcs-media
          type: gcs_file_multipart
          parameters:
            providers: '["whisper-file"]'
            allowedHosts: '["storage.googleapis.com"]'
            maxFileBytes: '104857600'
```

Set `provider` to an entry in the transform's nonempty `providers` list. Reserve each `gcs_file_multipart` provider for that transform.
When multiple `gcs_uri_multipart` transforms list the same provider, the first handles the request. Write `allowedHosts` as a JSON array in a YAML string,
as shown above. It must match `gcsSignedURLHosts`, which defaults to `storage.googleapis.com` when omitted or empty.
Set `maxFileBytes` to a positive byte limit for audio objects. Invalid transform parameters produce a `ValidationFailed` condition.
The signed URL must remain valid beyond the batch deadline (`created_at + completion_window`).
Use `body.file`; do not send `body.gcs_uri` or a non-empty `body.file_base64`.
`response_format` must be `json` or `verbose_json` or absent.

To cap each shared PostgreSQL pool used by the API server, processor, and GC,
set `spec.dbClient.postgresql.pool.maxConnections`. A positive value overrides
`pool_max_conns` in the PostgreSQL URL; each pool uses at least two connections.
Zero or omission preserves the URL's `pool_max_conns` when set, otherwise the
pgx default. This is separate from
`spec.processor.asyncConfig.sql.maxConnections`, which caps the async SQL queue
pool.

#### API server tenant and proxy token checks

The API server can require a shared token in `X-Gateway-Token` and a tenant
header (`X-MaaS-Username` by default). The operator renders
`spec.apiServer.config.allowAnonymousTenant: true` when the field is unset, to
preserve the API server's previous behavior and keep existing gateways running
after an upgrade. With this setting, the proxy token is not checked; requests
without a tenant header use the `default` tenant, while a supplied tenant
header is still used.

At startup, the API server logs when anonymous tenants are allowed:

```text
anonymous tenant allowed: the proxy token is not checked and requests without the tenant header are served as the default tenant
```

> **Warning:** when these checks are off, the API server trusts the tenant
> header from any client that can reach its Service. Keep it reachable only
> through the authenticated proxy, and have that proxy replace the tenant
> header with the value from the authenticated identity.

To enable both checks, prepare the Secret and auth proxy before changing the
field:

1. Add a token under the `apiserver-proxy-token` key in the Secret named by
   `spec.secretRef`. For the default installation Secret:

   ```bash
   TOKEN=$(openssl rand -hex 32)
   builtin printf '{"stringData":{"apiserver-proxy-token":"%s"}}' "$TOKEN" |
     oc -n "$NAMESPACE" patch secret batch-gateway-secrets --type merge \
       --patch-file /dev/stdin
   ```

   The token is sent through standard input, not exposed in the `oc` process arguments.

2. Configure the auth proxy to send that token in `X-Gateway-Token` and set
   the tenant header from the authenticated identity, replacing any value the
   client sent. With Kuadrant, add both headers to the batch route's AuthPolicy:

   ```yaml
   spec:
     rules:
       response:
         success:
           headers:
             x-maas-username:
               plain:
                 selector: auth.identity.user.username # depends on the authentication method
             x-gateway-token:
               plain:
                 value: "<TOKEN>" # same value as apiserver-proxy-token
   ```

   Anyone who can read AuthPolicies in the namespace can read a token in
   `plain.value`; restrict that access like the Secret.

After both are ready, set:

```yaml
spec:
  apiServer:
    config:
      allowAnonymousTenant: false
```

The API server reads the token at startup. Restart it after rotating the token
in the Secret and auth proxy. The local development samples enable anonymous
tenants because they do not set up an auth proxy.

Check that a request through the auth proxy succeeds and an unauthenticated
request sent directly to the API server Service returns `401`.

If you roll back to an operator release without this field, the older operator
does not render it. An API server from before these checks keeps serving
without them. A newer API server may enforce the checks when the setting is
missing and will not start without the `apiserver-proxy-token` Secret key.
See the Batch Gateway [security guide](https://github.com/llm-d/llm-d-batch-gateway/blob/main/docs/guides/security.md)
for how the API server handles the token and tenant header.

This option requires a Batch Gateway chart revision with API-server
NetworkPolicy support. The operator creates no API-server `NetworkPolicy` unless
`spec.apiServer.networkPolicy.enabled` is `true`; when omitted or false, this
feature does not restrict ingress. When enabled, `api.from` must list allowed
peers. An empty or omitted `observability.from` allows no peers to reach the
observability port. Each peer follows native Kubernetes `NetworkPolicyPeer`
rules.

### Step 3: Create LLMBatchGateway CR

```bash
oc apply -f - <<EOF
apiVersion: batch.llm-d.ai/v1alpha1
kind: LLMBatchGateway
metadata:
  name: batch-gateway
  namespace: $NAMESPACE
spec:
  secretRef:
    name: batch-gateway-secrets
  dbBackend: postgresql
  extraEndpoints:
  - /v1/classify
  fileStorage:
    s3:
      region: us-east-1
      endpoint: http://seaweedfs.$NAMESPACE.svc.cluster.local:8333
      accessKeyId: ${SEAWEEDFS_ACCESS_KEY}
      usePathStyle: true
      autoCreateBucket: true
  apiServer:
    replicas: 1
  processor:
    replicas: 1
    config:
      inputFileDiskBudgetPercent: 10
      progressUpdateInterval: 15s
    # Batch requests are always dispatched asynchronously. Each model maps to
    # an inference pool; asyncConfig configures the async processor.
    modelGateways:
      llama-3:
        inferencePoolName: llama-pool
    asyncConfig:
      concurrency: 8
      drainTimeout: 2m
      resultPollTimeout: 30s
      inferenceGateway:
        url: http://inference-gateway.default.svc.cluster.local:8000
      redis:
        requestPathURL: /v1/completions
        pollIntervalMs: 1000
        batchSize: 10
        queuesConfig:
        - name: "llm-d-async:requests:llama-pool"
          workerPoolID: default
  gc:
    interval: 30m
EOF
```

#### Nested dispatch gates

Gate trees can contain at most 32 levels, counting the outer gate as level one.
The operator validates nested gate JSON before Kubernetes expands variables in
the dispatcher’s queue configuration argument. For a queue parameter that
accepts an integer string, such as `local-max-concurrency`'s `limit`, quote the
reference in JSON: `"limit": "$(LIMIT)"`, not `"limit": $(LIMIT)`. The variable
must exist in the dispatcher pod and expand to an integer. Worker-pool gate
configuration is mounted as a file and does not undergo argument expansion.

#### Media endpoints (audio transcription/translation, image edits)

`/v1/audio/transcriptions`, `/v1/audio/translations` (vLLM) and `/v1/images/edits` (vllm-omni) accept only `multipart/form-data`. To batch them, list them in `extraEndpoints` and add the llm-d-async `s3_multipart` request transform, which rewrites each JSON batch line into the multipart body. This requires upstream llm-d-async v1.1 or later.

```yaml
spec:
  extraEndpoints:
  - /v1/audio/transcriptions
  - /v1/audio/translations
  - /v1/images/edits
  processor:
    asyncConfig:
      transformConfig:
        requestTransforms:
        - name: media
          type: s3_multipart
```

With `fileStorage.s3`, the operator fills the transform parameters you leave unset from the file store: `endpoint`, `region`, `usePathStyle`, and `allowedBuckets` (the files bucket only). Explicit parameters take precedence, except that an empty region also uses the file-store default. Values other than strings are written as JSON in a string, for example:

```yaml
        - name: media
          type: s3_multipart
          parameters:
            allowedBuckets: '["batch-files","shared-media"]'
            maxFileBytes: "26214400"
```

The effective `region` must be non-empty. A non-empty transform region takes precedence; a missing or explicitly empty region uses `fileStorage.s3.region`. If neither provides a non-empty region, the operator rejects the resource instead of relying on the async pod's AWS environment or shared AWS configuration. Other explicit overrides are kept as written and pass validation: an empty `endpoint` makes the transform use AWS S3 instead of the file-store endpoint, and `usePathStyle: false` disables path-style addressing even when the file store uses it.

The operator rejects the resource, with a `ValidationFailed` condition, when an `s3_multipart` transform has no `fileStorage.s3` or has invalid parameters (an unknown name, a value of the wrong type, an empty effective `region`, an empty `allowedBuckets`, or a non-http(s) `endpoint`). This catches configuration errors before deployment instead of leaving the async processor unable to serve requests.

When `fileStorage.s3.accessKeyId` is set, the operator also gives the async processor `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` from the `s3-secret-access-key` key of `secretRef`. That is the gateway's own key, with read and write access to the whole files bucket, although the transform only reads objects. Without `accessKeyId`, the transform uses the AWS SDK default credential chain. With workload identity (IRSA, GKE Workload Identity), give the async processor's ServiceAccount the same binding as the gateway's: it is a separate ServiceAccount and does not inherit the gateway's annotations.

Batch lines reference media as `s3://bucket/key` or base64 `data:` URLs. With a batch-gateway processor that includes llm-d/llm-d-batch-gateway#789, an `s3://` reference into the files bucket outside the batch tenant's folder fails the batch at ingestion, and so does a key with a `.` or `..` segment in any bucket. Other buckets are checked only against `allowedBuckets`, and every tenant can read them: never add a bucket there that holds data a tenant must not see.

Before rolling the operator back to a release without this support, remove the `s3_multipart` transform: an older operator renders neither the defaults nor the credentials, and the async processor then fails to start.

### Step 4: Check Batch Gateway status

```bash
$ oc get llmbatchgateway -n batch-api
NAMESPACE   NAME            READY   API-READY   PROC-READY   GC-READY   ASYNC-READY   AGE
batch-api   batch-gateway   True    1           1            1          1             20s

$ oc get pods -n batch-api
NAME                                          READY   STATUS    RESTARTS   AGE
batch-gateway-apiserver-79b49fc6ff-d9fbh      1/1     Running   0          25s
batch-gateway-gc-64987bc9c4-xqrtb             1/1     Running   0          25s
batch-gateway-processor-7cc44bf4dd-m9jbk      1/1     Running   0          25s
batch-gateway-async-processor-6b7d9c4f5-tl2xw  1/1     Running   0          25s

$ oc get llmbatchgateway batch-gateway -n batch-api -o yaml
apiVersion: batch.llm-d.ai/v1alpha1
kind: LLMBatchGateway
metadata:
  name: batch-gateway
  namespace: batch-api
spec:
  apiServer:
    replicas: 1
  dbBackend: postgresql
  fileStorage:
    s3:
      accessKeyId: <generated-access-key>
      autoCreateBucket: true
      endpoint: http://seaweedfs.batch-api.svc.cluster.local:8333
      region: us-east-1
      usePathStyle: true
  gc:
    interval: 30m
  processor:
    asyncConfig:
      concurrency: 8
      drainTimeout: 2m
      resultPollTimeout: 30s
    modelGateways:
      llama-3:
        inferencePoolName: llama-pool
    replicas: 1
  secretRef:
    name: batch-gateway-secrets
status:
  componentStatus:
    apiServer:
      readyReplicas: 1
      replicas: 1
    gc:
      readyReplicas: 1
      replicas: 1
    processor:
      readyReplicas: 1
      replicas: 1
    asyncProcessor:
      readyReplicas: 1
      replicas: 1
  conditions:
  - message: API server: 1/1 replicas ready
    reason: Available
    status: "True"
    type: APIServerAvailable
  - message: Processor: 1/1 replicas ready
    reason: Available
    status: "True"
    type: ProcessorAvailable
  - message: GC: 1/1 replicas ready
    reason: Available
    status: "True"
    type: GCAvailable
  - message: Async processor: 1/1 replicas ready
    reason: Available
    status: "True"
    type: AsyncProcessorAvailable
  - message: All components are fully rolled out
    reason: AllComponentsReady
    status: "True"
    type: Ready
```

## Disable / Remove

```bash
# Disable AI Gateway (removes operators in reverse order)
oc patch datasciencecluster default-dsc --type merge \
    -p '{"spec":{"components":{"aigateway":{"managementState":"Removed"}}}}'

# Delete LLMBatchGateway CR and namespace
oc delete llmbatchgateway batch-gateway -n batch-api
oc delete namespace batch-api
```

## References

- [ai-gateway-operator architecture](https://github.com/opendatahub-io/ai-gateway-operator/blob/main/docs/architecture.md)
- [Development workflow](dev-workflow.md)

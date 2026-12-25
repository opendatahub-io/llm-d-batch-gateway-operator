# PR Build Validation

This repository validates the exact image Konflux builds from pull requests.

## What is validated

- Builds `Dockerfile.konflux` with build context `.`.
- Confirms the image runs as user `1001:1001` with entrypoint `/manager`.
- Confirms the image contains the Batch Gateway and llm-d-async Helm charts.
- Confirms the manager binary defines the chart-path, metrics, and health flags.
- Preserves the pinned UBI builder/runtime images, `CGO_ENABLED=1`, `GOEXPERIMENT=strictfipsruntime`, and full-SHA chart pins.

The PR PipelineRun builds one image, `quay.io/opendatahub/odh-batch-gateway-operator:odh-pr`, for `linux/x86_64`. It does not set `build-args`, `hermetic`, `prefetch-input`, or `build-platforms`, so the validator intentionally builds one non-hermetic amd64 image.

## What is not duplicated

- Unit tests, linting, generated-file checks, and operator integration are already covered by `CI` and `Integration Tests`.
- Kustomize rendering is already covered by `Verify Manifest Builds`.
- `DataScienceCluster` and `AIGateway` reconciliation remain in `opendatahub-operator` and `ai-gateway-operator`; this repository does not claim that coverage.

## Local run

```bash
CONTAINER_TOOL=docker ./hack/validate-build.sh
```

Set `CONTAINER_TOOL=podman` on systems that use Podman.

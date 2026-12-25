#!/usr/bin/env bash
set -euo pipefail

IMAGE_NAME="${IMAGE_NAME:-odh-batch-gateway-operator:pr-validation}"
CONTAINER_TOOL="${CONTAINER_TOOL:-docker}"
DOCKERFILE="${DOCKERFILE:-Dockerfile.konflux}"
PIPELINE_RUN=".tekton/odh-batch-gateway-operator-pull-request.yaml"

fail() {
  printf 'build validation: %s\n' "$1" >&2
  exit 1
}

command -v "$CONTAINER_TOOL" >/dev/null 2>&1 ||
  fail "container tool '$CONTAINER_TOOL' is required"

for input in "$DOCKERFILE" go.mod go.sum Makefile cmd api internal "$PIPELINE_RUN"; do
  [[ -e "$input" ]] || fail "missing build input: $input"
done

grep -A2 'name: dockerfile' "$PIPELINE_RUN" | grep -Fq 'value: Dockerfile.konflux' ||
  fail "PipelineRun no longer builds Dockerfile.konflux"
grep -A2 'name: path-context' "$PIPELINE_RUN" | grep -Fq 'value: .' ||
  fail "PipelineRun path-context is no longer '.'"
grep -A2 'name: output-image' "$PIPELINE_RUN" |
  grep -Fq 'value: quay.io/opendatahub/odh-batch-gateway-operator:odh-pr' ||
  fail "PipelineRun output image changed"
grep -Fq 'value: pipeline/multi-arch-container-build.yaml' "$PIPELINE_RUN" ||
  fail "PipelineRun no longer uses multi-arch-container-build.yaml"
grep -Eq 'value: [0-9a-f]{40}' "$PIPELINE_RUN" ||
  fail "PipelineRun pipelineRef revision is not a full SHA"

for param in build-args hermetic prefetch-input build-platforms; do
  if grep -q "name: $param" "$PIPELINE_RUN"; then
    fail "PipelineRun now sets $param; update this validator to match Konflux"
  fi
done

grep -Eq '^FROM registry\.access\.redhat\.com/ubi9/go-toolset:1\.27\.5-[0-9]+@sha256:[0-9a-f]{64} AS builder$' "$DOCKERFILE" ||
  fail "builder image is not the pinned UBI9 Go 1.27.5 image"
grep -Eq '^FROM registry\.access\.redhat\.com/ubi10/ubi-minimal:10\.2@sha256:[0-9a-f]{64}$' "$DOCKERFILE" ||
  fail "runtime image is not the pinned UBI10 minimal image"
grep -Fq 'ARG CGO_ENABLED=1' "$DOCKERFILE" ||
  fail "CGO_ENABLED=1 is missing"
grep -Fq 'GOEXPERIMENT=strictfipsruntime' "$DOCKERFILE" ||
  fail "strictfipsruntime is missing from the Go build"
grep -Fq 'USER 1001:1001' "$DOCKERFILE" ||
  fail "runtime user is not 1001:1001"
grep -Fq 'ENTRYPOINT ["/manager"]' "$DOCKERFILE" ||
  fail "entrypoint is not /manager"
grep -Eq '^BATCH_GATEWAY_REF[[:space:]]+\?=[[:space:]]+[0-9a-f]{40}$' Makefile ||
  fail "BATCH_GATEWAY_REF is not pinned to a full SHA"
grep -Eq '^LLM_D_ASYNC_REF[[:space:]]+\?=[[:space:]]+[0-9a-f]{40}$' Makefile ||
  fail "LLM_D_ASYNC_REF is not pinned to a full SHA"

"$CONTAINER_TOOL" build -f "$DOCKERFILE" -t "$IMAGE_NAME" .

user="$($CONTAINER_TOOL image inspect "$IMAGE_NAME" --format '{{.Config.User}}')"
entrypoint="$($CONTAINER_TOOL image inspect "$IMAGE_NAME" --format '{{json .Config.Entrypoint}}')"
[[ "$user" == "1001:1001" ]] || fail "image user is '$user', expected 1001:1001"
[[ "$entrypoint" == '["/manager"]' ]] || fail "image entrypoint is '$entrypoint', expected ['/manager']"

workdir="$(mktemp -d)"
cid=""
trap 'if [[ -n "${cid:-}" ]]; then "$CONTAINER_TOOL" rm -f "$cid" >/dev/null 2>&1 || true; fi; rm -rf "$workdir"' EXIT
cid="$($CONTAINER_TOOL create "$IMAGE_NAME")"
"$CONTAINER_TOOL" cp "$cid:/charts/batch-gateway/Chart.yaml" "$workdir/batch-gateway-chart.yaml"
"$CONTAINER_TOOL" cp "$cid:/charts/llm-d-async/Chart.yaml" "$workdir/llm-d-async-chart.yaml"
[[ -s "$workdir/batch-gateway-chart.yaml" ]] || fail "embedded Batch Gateway Chart.yaml is missing or empty"
[[ -s "$workdir/llm-d-async-chart.yaml" ]] || fail "embedded llm-d-async Chart.yaml is missing or empty"

set +e
help_output="$("$CONTAINER_TOOL" run --rm --entrypoint /manager "$IMAGE_NAME" --help 2>&1)"
status=$?
set -e
case "$status" in
  0|2) ;;
  *) fail "manager --help exited with status $status" ;;
esac
for flag in --batch-gateway-chart-path --async-chart-path --metrics-bind-address --health-probe-bind-address; do
  grep -q -- "$flag" <<< "$help_output" ||
    fail "manager --help does not define $flag"
done

printf 'build validation: passed for %s\n' "$IMAGE_NAME"

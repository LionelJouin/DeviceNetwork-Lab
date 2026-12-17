#!/usr/bin/env bash
# run.sh DEVICENETWORK_DIR
#
# Runs llm-d with prefill/decode disaggregation on the lab, the KV cache
# crossing the nodes over the RDMA NICs DeviceNetwork attaches to the Pods:
# creates the cluster, deploys DeviceNetwork from its sources in
# DEVICENETWORK_DIR, the llm-d router and the model servers, then checks a
# request with check.sh.
#
# Requires dnlab (make build), docker, kubectl, helm and jq.
set -euo pipefail

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$DIR/../.." && pwd)"
DEVICENETWORK_DIR="${1:?usage: run.sh DEVICENETWORK_DIR}"

# The release of the Gateway API Inference Extension holding the CRD of the
# InferencePool, which the llm-d router serves.
GAIE_VERSION=v1.6.2
LLM_D_ROUTER_VERSION=v1.1.0

dnlab="$ROOT/bin/dnlab"

echo "=== Building the images ==="
docker build -q -t devicenetwork:lab -f "$DEVICENETWORK_DIR/build/Dockerfile" "$DEVICENETWORK_DIR"
docker build -q -t dnlab/vllm-rdma:latest "$DIR/image"

echo "=== Creating the cluster ==="
"$dnlab" create --config "$DIR/cluster.yaml"
KUBECONFIG="$("$dnlab" kubeconfig llm-d)"
export KUBECONFIG
echo "Loading the images into the nodes"
"$dnlab" load llm-d devicenetwork:lab dnlab/vllm-rdma:latest

echo "=== Deploying DeviceNetwork ==="
sed -e 's|image:.*|image: docker.io/library/devicenetwork:lab|' -e 's|imagePullPolicy:.*|imagePullPolicy: Never|' \
    "$DEVICENETWORK_DIR"/deployment/*.yaml | kubectl apply -f -
kubectl rollout status daemonset/devicenetwork --timeout=120s

echo "=== Deploying the llm-d router ==="
kubectl create namespace llm-d
kubectl apply -f "https://github.com/kubernetes-sigs/gateway-api-inference-extension/releases/download/${GAIE_VERSION}/v1-manifests.yaml"
# The chart is public: it is pulled with the empty credentials of the
# registry directory, so that stale ones for ghcr.io on the host do not get
# the pull denied.
DOCKER_CONFIG="$DIR/registry" helm install llm-d oci://ghcr.io/llm-d/charts/llm-d-router-standalone \
    --registry-config "$DIR/registry/config.json" --version "$LLM_D_ROUTER_VERSION" \
    --namespace llm-d -f "$DIR/manifests/router-values.yaml" > /dev/null
kubectl -n llm-d rollout status deployment/llm-d-epp --timeout=300s

echo "=== Deploying the model servers ==="
kubectl apply -f "$DIR/manifests/network.yaml"
kubectl apply -f "$DIR/manifests/model-servers.yaml"
kubectl -n llm-d rollout status deployment/prefill --timeout=600s
kubectl -n llm-d rollout status deployment/decode --timeout=600s

"$DIR/check.sh"

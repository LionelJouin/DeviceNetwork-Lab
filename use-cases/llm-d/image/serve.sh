#!/usr/bin/env bash
# serve.sh prefill|decode
#
# Serves the model with vLLM on CPU, as the prefill or the decode instance of
# a disaggregated deployment. The NixlConnector moves the KV cache from the
# prefill instance to the decode instance with NIXL, on UCX restricted to the
# RDMA device DeviceNetwork attached to the Pod.
set -euo pipefail

role="$1"
case "$role" in
    prefill) kv_role=kv_producer port=8000 ;;
    decode)  kv_role=kv_consumer port=8200 ;;
    *) echo "unknown role $role" >&2; exit 1 ;;
esac

# The RDMA devices of a Pod are those DeviceNetwork moved into its network
# namespace: exactly one is expected.
mapfile -t devices < <(ls /sys/class/infiniband)
if (( ${#devices[@]} != 1 )); then
    echo "expected 1 RDMA device in the Pod, got ${#devices[@]}: ${devices[*]}" >&2
    exit 1
fi

# Only this device, and only its datagram transport: with no TCP and no shared
# memory to fall back to, a KV cache that arrives came over RDMA. UCX needs a
# shared receive queue for reliable connections, which the ionic RDMA driver
# does not have.
export UCX_NET_DEVICES="${devices[0]}:1"
export UCX_TLS=ud
# Makes UCX log the transport it selects for each operation.
export UCX_PROTO_INFO=y

# kv_buffer_device defaults to cuda. kv_load_failure_policy=fail: the decode
# instance fails a request whose KV cache did not arrive, instead of computing
# it again itself, which would hide a broken transfer.
# The KV cache is 256 MiB: the RDMA driver needs a contiguous kernel
# allocation that grows with the memory registered.
exec vllm serve "$MODEL" --host 0.0.0.0 --port "$port" --enforce-eager \
    --kv-cache-memory-bytes 268435456 \
    --kv-transfer-config "{\"kv_connector\":\"NixlConnector\",\"kv_role\":\"${kv_role}\",\"kv_buffer_device\":\"cpu\",\"kv_load_failure_policy\":\"fail\"}"

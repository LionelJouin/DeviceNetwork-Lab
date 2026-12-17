#!/usr/bin/env bash
# Sends one completion request to the llm-d router and checks that:
#   1. the request succeeds;
#   2. the prefill and the decode instances run on different nodes, each with
#      an RDMA device DeviceNetwork moved into its Pod;
#   3. the decode instance received the KV cache of the whole prompt from the
#      prefill instance, without a failed transfer;
#   4. UCX selected that RDMA device for every operation, and nothing else;
#   5. the RDMA device of the prefill Pod sent at least that many bytes.
#
# Requires dnlab (make build), kubectl and jq.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
KUBECONFIG="$("$ROOT/bin/dnlab" kubeconfig llm-d)"
export KUBECONFIG

PROMPT_REPEAT=60
failures=0

check() {
    local desc="$1"
    shift
    if "$@"; then
        echo "  ok    ${desc}"
    else
        echo "  FAIL  ${desc}"
        failures=$(( failures + 1 ))
    fi
}

# in_pod ROLE COMMAND... runs a command in the vLLM container of an instance.
in_pod() {
    local role="$1"
    shift
    kubectl -n llm-d exec "deployment/${role}" -c vllm -- "$@"
}

# metric ROLE PORT NAME prints the value of a vLLM Prometheus metric. awk
# reads the metrics to their end: leaving early would break the pipe.
metric() {
    in_pod "$1" curl -s "localhost:$2/metrics" \
        | awk -v m="vllm:$3" 'index($1, m "{") == 1 && !found { printf "%d\n", $2; found = 1 }'
}

# sent_bytes prints what the RDMA device of the prefill Pod has sent.
sent_bytes() {
    in_pod prefill sh -c 'cat /sys/class/infiniband/*/ports/1/hw_counters/total_bytes_sent'
}

node_of() {
    kubectl -n llm-d get pod -l "llm-d.ai/role=$1" -o jsonpath='{.items[0].spec.nodeName}'
}

echo "=== llm-d: prefill/decode disaggregation over RDMA ==="
prefill_node=$(node_of prefill)
decode_node=$(node_of decode)
prefill_device=$(in_pod prefill ls /sys/class/infiniband)
decode_device=$(in_pod decode ls /sys/class/infiniband)

model=$(in_pod decode printenv MODEL)
# The prompt starts with something no earlier request had: the instances keep
# the KV cache of the prompts they have seen, and what the decode instance
# already has is not transferred.
prompt="Request ${RANDOM}${RANDOM}. $(printf 'The quick brown fox jumps over the lazy dog. %.0s' $(seq 1 "$PROMPT_REPEAT"))"
# The counters are compared before and after the request: the check can be
# run again.
sent_before=$(sent_bytes)
kv_bytes_before=$(metric decode 8200 nixl_bytes_transferred_sum)
kv_failed_before=$(metric decode 8200 nixl_num_failed_transfers_total)
kv_hits_before=$(metric decode 8200 external_prefix_cache_hits_total)
response=$(in_pod decode curl -s -m 300 http://llm-d-epp.llm-d.svc/v1/completions -H 'Content-Type: application/json' \
    -d "{\"model\":\"${model}\",\"prompt\":\"${prompt}\",\"max_tokens\":16,\"temperature\":0}")
sent_after=$(sent_bytes)

text=$(jq -r '.choices[0].text // empty' <<< "$response" 2>/dev/null || true)
prompt_tokens=$(jq -r '.usage.prompt_tokens // 0' <<< "$response" 2>/dev/null || echo 0)
kv_bytes=$(( $(metric decode 8200 nixl_bytes_transferred_sum) - kv_bytes_before ))
kv_failed=$(( $(metric decode 8200 nixl_num_failed_transfers_total) - kv_failed_before ))
kv_hits=$(( $(metric decode 8200 external_prefix_cache_hits_total) - kv_hits_before ))
# Every transport and device UCX selected, for any operation, in both
# instances: the Config column of the tables UCX_PROTO_INFO logs.
ucx_selected=$(for role in prefill decode; do
    kubectl -n llm-d logs "deployment/${role}" -c vllm | grep -a -E '^\[[0-9.]+\] \[' || true
done | grep -a -oE '\| [a-z_0-9]+/[A-Za-z0-9_]+(:[0-9]+)? +\|' | tr -d '| ' | sort -u | tr '\n' ' ' || true)
expected=$(printf '%s\n' "ud_verbs/${prefill_device}:1" "ud_verbs/${decode_device}:1" | sort -u | tr '\n' ' ')
sent=$(( sent_after - sent_before ))

echo "  completion: $(head -c 70 <<< "${text//$'\n'/ }")"
check "the request succeeded (${prompt_tokens} prompt tokens)" \
    test -n "$text" -a "$prompt_tokens" -gt 0
check "prefill runs on ${prefill_node} with ${prefill_device:-no RDMA device}, decode on ${decode_node} with ${decode_device:-no RDMA device}" \
    test -n "$prefill_device" -a -n "$decode_device" -a "$prefill_node" != "$decode_node"
check "decode received the KV cache: ${kv_bytes} bytes, ${kv_failed} failed transfers" \
    test "$kv_bytes" -gt 0 -a "$kv_failed" -eq 0
check "decode took all ${prompt_tokens} prompt tokens from the transferred KV cache (${kv_hits})" \
    test "$kv_hits" -eq "$prompt_tokens" -a "$prompt_tokens" -gt 0
check "UCX selected ${expected}and nothing else, so no TCP (selected: ${ucx_selected:-nothing})" \
    test "$ucx_selected" = "$expected"
check "${prefill_device} of the prefill Pod sent ${sent} bytes, at least the KV cache" \
    test "$sent" -ge "$kv_bytes" -a "$sent" -gt 0

if (( failures )); then
    echo "=== llm-d: FAILED (${failures}) ==="
    exit 1
fi
echo "=== llm-d: PASSED ==="

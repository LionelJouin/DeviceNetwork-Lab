# llm-d

[llm-d](https://github.com/llm-d/llm-d) with prefill/decode disaggregation: a request is processed by a prefill instance on one node, then by a decode instance on another, and the KV cache moves between them over RDMA NICs that DeviceNetwork attaches to the Pods.

```bash
make build
use-cases/llm-d/run.sh ../DeviceNetwork
```

`run.sh` takes the path of the DeviceNetwork sources. It needs `docker`, `kubectl`, `helm` and `jq`, and about 16 GiB of memory for the three nodes. It:

1. builds the DeviceNetwork image and a vLLM image for CPU with NIXL and UCX (`image/`, several minutes the first time);
2. creates the cluster of `cluster.yaml`: a control plane node and two nodes with RDMA NICs;
3. deploys DeviceNetwork, the llm-d router and the model servers (`manifests/`);
4. runs `check.sh`.

`check.sh` sends one request to the llm-d router and fails unless the KV cache of the whole prompt reached the decode instance over the RDMA devices. It can be run again on the running cluster.

```bash
./bin/dnlab delete llm-d
```

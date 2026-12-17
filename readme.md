# DeviceNetwork Lab

DeviceNetwork Lab runs Kubernetes clusters on emulated hardware, to try and test [DeviceNetwork](https://github.com/LionelJouin/DeviceNetwork) with the workloads it is made for, on a laptop or in CI, with no special hardware.

Each node is a virtual machine whose hardware is declared: NUMA nodes, PCIe roots, SR-IOV NICs, RDMA NICs and NVMe drives. Nodes can be identical or all different, and the use cases run real software on top, starting with llm-d moving its KV cache between nodes over RDMA.

## Use Cases

- **AI / ML inference** -- [llm-d](use-cases/llm-d) with prefill/decode disaggregation: the KV cache moves between two nodes over RDMA NICs that DeviceNetwork attaches to the Pods. No GPU, no RDMA hardware.
- **Telco / 5G** *(planned)* -- A 5G core (Open5GS, free5GC) and RAN (OpenAirInterface) with several secondary interfaces per Pod.
- **Fast data path** *(planned)* -- DPDK on a userspace driver, on AF_PACKET and on AF_XDP, aligned with CPUs and hugepages.
- **Topology alignment** *(planned)* -- NVMe, NIC, CPU and memory on the same NUMA node and PCIe root, for peer-to-peer DMA.

The goals, the design and the state of each use case are tracked in [docs/goals.md](docs/goals.md).

## How It Works

A `NodeProfile` describes the hardware of a machine:

```yaml
apiVersion: lab.devicenetwork.io/v1alpha1
kind: NodeProfile
name: accelerated
numaNodes:
- cpus: 4
  memory: 4Gi
  pcieRoots:
  - devices: # An RDMA NIC and an NVMe drive on the same PCIe root.
    - name: rdma0
      type: RDMANIC
    - name: nvme0
      type: NVMe
      nvme:
        size: 1Gi
- cpus: 2
  memory: 2Gi
  pcieRoots:
  - devices: # An SR-IOV NIC with 4 virtual functions, on the other NUMA node.
    - name: sriov0
      type: SRIOVNIC
      sriovNIC:
        network: data
        vfs: 4
```

A `Cluster` is a list of nodes, each with a profile:

```yaml
apiVersion: lab.devicenetwork.io/v1alpha1
kind: Cluster
name: llm-d
nodes:
- name: control-plane
  role: ControlPlane
  profile: ../../environment/profiles/plain.yaml
- name: worker1
  role: Worker
  profile: ../../environment/profiles/accelerated.yaml
- name: worker2
  role: Worker
  profile: ../../environment/profiles/accelerated.yaml
```

`dnlab` starts one QEMU virtual machine per node with that hardware, connects the NICs of the nodes together, and starts Kubernetes (k3s) on them. It fails if a node does not come up with the hardware of its profile. Nothing needs root on the host.

## Quick Start

Requirements: Linux with KVM, QEMU 10.1 or later, Go, and Docker to load images into the nodes.

Build `dnlab` and create a one-node cluster with every kind of device:

```bash
make build
./bin/dnlab create --config environment/clusters/minimal.yaml
export KUBECONFIG=$(./bin/dnlab kubeconfig minimal)
kubectl get nodes
```

The first cluster takes a few minutes: the image of the nodes is built once and kept.

Look at the hardware of the node, then delete the cluster:

```bash
./bin/dnlab ssh minimal node1 rdma link show
./bin/dnlab delete minimal
```

Run the llm-d use case, with DeviceNetwork built from its sources:

```bash
use-cases/llm-d/run.sh ../DeviceNetwork
```

## License

This project is licensed under the Apache License 2.0 - see the [LICENSE](LICENSE) file for details.

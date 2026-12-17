package cluster_test

import (
	"strings"
	"testing"

	"github.com/lioneljouin/devicenetwork-lab/pkg/apis/v1alpha1"
	"github.com/lioneljouin/devicenetwork-lab/pkg/cluster"
	"github.com/lioneljouin/devicenetwork-lab/pkg/config"
)

func TestDevicesScript(t *testing.T) {
	// The script is the functions of the lab, which are the same for every
	// node, then the calls of the node.
	functions := cluster.DevicesScript(config.Node{})[:strings.Index(cluster.DevicesScript(config.Node{}), "rdma_devices\n")]

	tests := []struct {
		name string
		node config.Node
		want string
	}{
		{
			name: "node with no device",
			node: config.Node{Index: 1, NUMANodes: []config.NUMANode{{CPUs: 2, MemoryMiB: 4096}}},
			want: "numa_node 0 2\n" +
				"rdma_devices\n",
		},
		{
			name: "node with two NUMA nodes and every kind of device",
			node: config.Node{
				Index:     2,
				NUMANodes: []config.NUMANode{{CPUs: 4, MemoryMiB: 2048}, {CPUs: 2, MemoryMiB: 1024}},
				PCIeRoots: []config.PCIeRoot{
					{NUMANode: 0, Devices: []config.Device{
						{Name: "rdma0", Type: v1alpha1.DeviceTypeRDMANIC, MAC: "52:54:00:02:01:00"},
						{Name: "nvme0", Type: v1alpha1.DeviceTypeNVMe, SizeMiB: 512, Serial: "lab-2-2"},
					}},
					{NUMANode: 1, Devices: []config.Device{
						{Name: "sriov0", Type: v1alpha1.DeviceTypeSRIOVNIC, MAC: "52:54:00:02:03:00", Network: "data", VFs: 2},
						{Name: "sriov1", Type: v1alpha1.DeviceTypeSRIOVNIC, MAC: "52:54:00:02:04:00", Network: "data"},
					}},
				},
			},
			want: "numa_node 0 4\n" +
				"numa_node 1 2\n" +
				"rdma_exclusive\n" +
				"rdma_nic 52:54:00:02:01:00 0 10\n" +
				"nvme_drive lab-2-2 0 10 512\n" +
				"sriov_nic 52:54:00:02:03:00 1 20 52:54:00:02:03:01 52:54:00:02:03:02\n" +
				"sriov_nic 52:54:00:02:04:00 1 20\n" +
				"rdma_devices\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := strings.TrimPrefix(cluster.DevicesScript(tt.node), functions); got != tt.want {
				t.Errorf("DevicesScript() calls =\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

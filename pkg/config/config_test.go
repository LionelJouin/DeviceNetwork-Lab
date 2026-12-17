package config_test

import (
	"reflect"
	"testing"

	"github.com/lioneljouin/devicenetwork-lab/pkg/apis/v1alpha1"
	"github.com/lioneljouin/devicenetwork-lab/pkg/config"
)

func TestResolve(t *testing.T) {
	profiles := map[string]v1alpha1.NodeProfile{
		"plain": {Name: "plain", NUMANodes: []v1alpha1.NUMANode{{CPUs: 2, Memory: "4Gi"}}},
		"devices": {Name: "devices", NUMANodes: []v1alpha1.NUMANode{
			{CPUs: 4, Memory: "2Gi", PCIeRoots: []v1alpha1.PCIeRoot{
				{Devices: []v1alpha1.Device{
					{Name: "rdma0", Type: v1alpha1.DeviceTypeRDMANIC},
					{Name: "nvme0", Type: v1alpha1.DeviceTypeNVMe, NVMe: &v1alpha1.NVMe{Size: "512Mi"}},
				}},
			}},
			{CPUs: 2, Memory: "1Gi", PCIeRoots: []v1alpha1.PCIeRoot{
				{Devices: []v1alpha1.Device{
					{Name: "sriov0", Type: v1alpha1.DeviceTypeSRIOVNIC, SRIOVNIC: &v1alpha1.SRIOVNIC{Network: "data", VFs: 2}},
				}},
			}},
		}},
		"no-numa":        {Name: "no-numa"},
		"no-cpu":         {Name: "no-cpu", NUMANodes: []v1alpha1.NUMANode{{Memory: "1Gi"}}},
		"bad-memory":     {Name: "bad-memory", NUMANodes: []v1alpha1.NUMANode{{CPUs: 1, Memory: "1G"}}},
		"unknown-device": {Name: "unknown-device", NUMANodes: []v1alpha1.NUMANode{{CPUs: 1, Memory: "1Gi", PCIeRoots: []v1alpha1.PCIeRoot{{Devices: []v1alpha1.Device{{Name: "gpu0", Type: "GPU"}}}}}}},
		"sriov-no-config": {Name: "sriov-no-config", NUMANodes: []v1alpha1.NUMANode{{CPUs: 1, Memory: "1Gi", PCIeRoots: []v1alpha1.PCIeRoot{{Devices: []v1alpha1.Device{
			{Name: "sriov0", Type: v1alpha1.DeviceTypeSRIOVNIC},
		}}}}}},
		"too-many-vfs": {Name: "too-many-vfs", NUMANodes: []v1alpha1.NUMANode{{CPUs: 1, Memory: "1Gi", PCIeRoots: []v1alpha1.PCIeRoot{{Devices: []v1alpha1.Device{
			{Name: "sriov0", Type: v1alpha1.DeviceTypeSRIOVNIC, SRIOVNIC: &v1alpha1.SRIOVNIC{Network: "data", VFs: 8}},
		}}}}}},
		"duplicate-device": {Name: "duplicate-device", NUMANodes: []v1alpha1.NUMANode{{CPUs: 1, Memory: "1Gi", PCIeRoots: []v1alpha1.PCIeRoot{{Devices: []v1alpha1.Device{
			{Name: "rdma0", Type: v1alpha1.DeviceTypeRDMANIC},
			{Name: "rdma0", Type: v1alpha1.DeviceTypeRDMANIC},
		}}}}}},
		"empty-root": {Name: "empty-root", NUMANodes: []v1alpha1.NUMANode{{CPUs: 1, Memory: "1Gi", PCIeRoots: []v1alpha1.PCIeRoot{{}}}}},
	}
	oneNode := func(profile string) v1alpha1.Cluster {
		return v1alpha1.Cluster{Name: "lab", Nodes: []v1alpha1.Node{{Name: "node1", Role: v1alpha1.RoleControlPlane, Profile: profile}}}
	}

	tests := []struct {
		name    string
		cluster v1alpha1.Cluster
		want    config.Cluster
		wantErr string
	}{
		{
			name: "two nodes with different profiles",
			cluster: v1alpha1.Cluster{Name: "lab", Nodes: []v1alpha1.Node{
				{Name: "control-plane", Role: v1alpha1.RoleControlPlane, Profile: "plain"},
				{Name: "worker", Role: v1alpha1.RoleWorker, Profile: "devices"},
			}},
			want: config.Cluster{Name: "lab", Nodes: []config.Node{
				{
					Name: "control-plane", Role: v1alpha1.RoleControlPlane, Index: 1, Profile: "plain",
					NUMANodes: []config.NUMANode{{CPUs: 2, MemoryMiB: 4096}},
				},
				{
					Name: "worker", Role: v1alpha1.RoleWorker, Index: 2, Profile: "devices",
					NUMANodes: []config.NUMANode{{CPUs: 4, MemoryMiB: 2048}, {CPUs: 2, MemoryMiB: 1024}},
					PCIeRoots: []config.PCIeRoot{
						{NUMANode: 0, Devices: []config.Device{
							{Name: "rdma0", Type: v1alpha1.DeviceTypeRDMANIC, MAC: "52:54:00:02:01:00"},
							{Name: "nvme0", Type: v1alpha1.DeviceTypeNVMe, SizeMiB: 512, Serial: "lab-2-2"},
						}},
						{NUMANode: 1, Devices: []config.Device{
							{Name: "sriov0", Type: v1alpha1.DeviceTypeSRIOVNIC, MAC: "52:54:00:02:03:00", Network: "data", VFs: 2},
						}},
					},
				},
			}},
		},
		{
			name:    "invalid cluster name",
			cluster: v1alpha1.Cluster{Name: "Lab"},
			wantErr: `cluster name "Lab" is not a DNS label of at most 32 characters`,
		},
		{
			name:    "no node",
			cluster: v1alpha1.Cluster{Name: "lab"},
			wantErr: "cluster lab: expected 1 to 64 nodes, got 0",
		},
		{
			name: "no control plane",
			cluster: v1alpha1.Cluster{Name: "lab", Nodes: []v1alpha1.Node{
				{Name: "worker", Role: v1alpha1.RoleWorker, Profile: "plain"},
			}},
			wantErr: "cluster lab: expected 1 node with role ControlPlane, got 0",
		},
		{
			name: "two control planes",
			cluster: v1alpha1.Cluster{Name: "lab", Nodes: []v1alpha1.Node{
				{Name: "node1", Role: v1alpha1.RoleControlPlane, Profile: "plain"},
				{Name: "node2", Role: v1alpha1.RoleControlPlane, Profile: "plain"},
			}},
			wantErr: "cluster lab: expected 1 node with role ControlPlane, got 2",
		},
		{
			name: "node defined twice",
			cluster: v1alpha1.Cluster{Name: "lab", Nodes: []v1alpha1.Node{
				{Name: "node1", Role: v1alpha1.RoleControlPlane, Profile: "plain"},
				{Name: "node1", Role: v1alpha1.RoleWorker, Profile: "plain"},
			}},
			wantErr: "node node1: defined twice",
		},
		{
			name: "unknown role",
			cluster: v1alpha1.Cluster{Name: "lab", Nodes: []v1alpha1.Node{
				{Name: "node1", Role: "Master", Profile: "plain"},
			}},
			wantErr: `node node1: role "Master" is not ControlPlane or Worker`,
		},
		{
			name:    "unknown profile",
			cluster: oneNode("missing"),
			wantErr: `node node1: no profile "missing"`,
		},
		{
			name:    "profile without NUMA node",
			cluster: oneNode("no-numa"),
			wantErr: "node node1, profile no-numa: expected at least 1 NUMA node",
		},
		{
			name:    "NUMA node without CPU",
			cluster: oneNode("no-cpu"),
			wantErr: "node node1, profile no-cpu: NUMA node 0: expected at least 1 CPU, got 0",
		},
		{
			name:    "memory with an unknown suffix",
			cluster: oneNode("bad-memory"),
			wantErr: `node node1, profile bad-memory: NUMA node 0: memory: "1G" is not a number with a Mi or Gi suffix`,
		},
		{
			name:    "unknown device type",
			cluster: oneNode("unknown-device"),
			wantErr: `node node1, profile unknown-device: device "gpu0": type "GPU" is not SRIOVNIC, RDMANIC or NVMe`,
		},
		{
			name:    "SR-IOV NIC without its configuration",
			cluster: oneNode("sriov-no-config"),
			wantErr: `node node1, profile sriov-no-config: device "sriov0": sriovNIC must be set for the type SRIOVNIC and only for it`,
		},
		{
			name:    "too many VFs",
			cluster: oneNode("too-many-vfs"),
			wantErr: `node node1, profile too-many-vfs: device "sriov0": expected 0 to 7 VFs, got 8`,
		},
		{
			name:    "device defined twice",
			cluster: oneNode("duplicate-device"),
			wantErr: "node node1, profile duplicate-device: device rdma0: defined twice",
		},
		{
			name:    "PCIe root without device",
			cluster: oneNode("empty-root"),
			wantErr: "node node1, profile empty-root: NUMA node 0: expected 1 to 14 devices in a PCIe root, got 0",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := config.Resolve(tt.cluster, profiles)
			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			if gotErr != tt.wantErr {
				t.Fatalf("Resolve() error = %q, want %q", gotErr, tt.wantErr)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Resolve() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseSize(t *testing.T) {
	tests := []struct {
		size    string
		want    int
		wantErr string
	}{
		{size: "512Mi", want: 512},
		{size: "2Gi", want: 2048},
		{size: "2G", wantErr: `"2G" is not a number with a Mi or Gi suffix`},
		{size: "", wantErr: `"" is not a number with a Mi or Gi suffix`},
		{size: "0Gi", wantErr: `"0Gi" is not a positive number with a Mi or Gi suffix`},
		{size: "1.5Gi", wantErr: `"1.5Gi" is not a positive number with a Mi or Gi suffix`},
	}
	for _, tt := range tests {
		t.Run(tt.size, func(t *testing.T) {
			got, err := config.ParseSize(tt.size)
			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			if got != tt.want || gotErr != tt.wantErr {
				t.Errorf("ParseSize(%q) = %d, %q, want %d, %q", tt.size, got, gotErr, tt.want, tt.wantErr)
			}
		})
	}
}

func TestLinkLocalAddress(t *testing.T) {
	tests := []struct {
		mac     string
		want    string
		wantErr string
	}{
		{mac: "52:54:00:02:01:00", want: "fe80::5054:ff:fe02:100"},
		{mac: "72:6f:63:6d:2d:01", want: "fe80::706f:63ff:fe6d:2d01"},
		{mac: "52:54:00:02:01", wantErr: `"52:54:00:02:01" is not a MAC address`},
		{mac: "52:54:00:02:01:zz", wantErr: `"52:54:00:02:01:zz" is not a MAC address`},
	}
	for _, tt := range tests {
		t.Run(tt.mac, func(t *testing.T) {
			got, err := config.LinkLocalAddress(tt.mac)
			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			if got != tt.want || gotErr != tt.wantErr {
				t.Errorf("LinkLocalAddress(%q) = %q, %q, want %q, %q", tt.mac, got, gotErr, tt.want, tt.wantErr)
			}
		})
	}
}

// Package config loads the Cluster and NodeProfile files and resolves them
// into the machines to start.
package config

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/lioneljouin/devicenetwork-lab/pkg/apis/v1alpha1"
)

const (
	// MaxNodes is bounded by the addresses derived from the index of a node.
	MaxNodes = 64
	// MaxPCIeRoots and MaxDevicesPerPCIeRoot are bounded by the 256 PCI bus
	// numbers of a machine: each root gets BusNumbersPerPCIeRoot of them, one
	// for itself and one for each of its root ports.
	MaxPCIeRoots          = 14
	MaxDevicesPerPCIeRoot = 14
	BusNumbersPerPCIeRoot = 16
	// MaxVFs is the number of virtual functions of an Intel 82576.
	MaxVFs = 7
	// MaxRDMANICs is the size of a rocm-ernic mesh.
	MaxRDMANICs = 64
)

var dnsLabel = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,30}[a-z0-9])?$`)

// Cluster is a resolved v1alpha1.Cluster.
type Cluster struct {
	Name  string `json:"name"`
	Nodes []Node `json:"nodes"`
}

// Node is a node of a Cluster, with the hardware of its profile.
type Node struct {
	Name string        `json:"name"`
	Role v1alpha1.Role `json:"role"`
	// Index is the position of the node in the cluster, from 1. The
	// addresses of the node derive from it.
	Index     int        `json:"index"`
	Profile   string     `json:"profile"`
	NUMANodes []NUMANode `json:"numaNodes"`
	// PCIeRoots of all the NUMA nodes, in order.
	PCIeRoots []PCIeRoot `json:"pcieRoots"`
}

// NUMANode is a NUMA node of a Node.
type NUMANode struct {
	CPUs      int `json:"cpus"`
	MemoryMiB int `json:"memoryMiB"`
}

// PCIeRoot is a PCIe host bridge of a Node.
type PCIeRoot struct {
	NUMANode int      `json:"numaNode"`
	Devices  []Device `json:"devices"`
}

// Device is a device of a PCIeRoot.
type Device struct {
	Name string              `json:"name"`
	Type v1alpha1.DeviceType `json:"type"`
	// MAC of the NICs. It identifies the device in the node.
	MAC string `json:"mac,omitempty"`
	// Network and VFs of an SRIOVNIC.
	Network string `json:"network,omitempty"`
	VFs     int    `json:"vfs,omitempty"`
	// SizeMiB and Serial of an NVMe drive. The serial identifies the device
	// in the node.
	SizeMiB int    `json:"sizeMiB,omitempty"`
	Serial  string `json:"serial,omitempty"`
}

// CPUs is the number of CPUs of the node.
func (n Node) CPUs() int {
	cpus := 0
	for _, numa := range n.NUMANodes {
		cpus += numa.CPUs
	}
	return cpus
}

// MemoryMiB is the memory of the node.
func (n Node) MemoryMiB() int {
	memory := 0
	for _, numa := range n.NUMANodes {
		memory += numa.MemoryMiB
	}
	return memory
}

// Devices are the devices of the node of a type, in order.
func (n Node) Devices(deviceType v1alpha1.DeviceType) []Device {
	var devices []Device
	for _, root := range n.PCIeRoots {
		for _, device := range root.Devices {
			if device.Type == deviceType {
				devices = append(devices, device)
			}
		}
	}
	return devices
}

// ControlPlane is the control plane node of the cluster.
func (c Cluster) ControlPlane() Node {
	for _, node := range c.Nodes {
		if node.Role == v1alpha1.RoleControlPlane {
			return node
		}
	}
	return Node{}
}

// Node is the node of the cluster with this name.
func (c Cluster) Node(name string) (Node, bool) {
	for _, node := range c.Nodes {
		if node.Name == name {
			return node, true
		}
	}
	return Node{}, false
}

// Networks are the Ethernet segments of the cluster, in order of appearance.
func (c Cluster) Networks() []string {
	var networks []string
	seen := map[string]bool{}
	for _, node := range c.Nodes {
		for _, device := range node.Devices(v1alpha1.DeviceTypeSRIOVNIC) {
			if !seen[device.Network] {
				seen[device.Network] = true
				networks = append(networks, device.Network)
			}
		}
	}
	return networks
}

// Load reads a Cluster file and the NodeProfile files it refers to.
func Load(path string) (Cluster, error) {
	var cluster v1alpha1.Cluster
	if err := readFile(path, v1alpha1.KindCluster, &cluster); err != nil {
		return Cluster{}, err
	}
	profiles := map[string]v1alpha1.NodeProfile{}
	for _, node := range cluster.Nodes {
		if _, ok := profiles[node.Profile]; ok || node.Profile == "" {
			continue
		}
		var profile v1alpha1.NodeProfile
		if err := readFile(filepath.Join(filepath.Dir(path), node.Profile), v1alpha1.KindNodeProfile, &profile); err != nil {
			return Cluster{}, err
		}
		profiles[node.Profile] = profile
	}
	return Resolve(cluster, profiles)
}

func readFile(path, kind string, into any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var meta v1alpha1.TypeMeta
	if err := yaml.Unmarshal(data, &meta); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if meta.APIVersion != v1alpha1.APIVersion || meta.Kind != kind {
		return fmt.Errorf("%s: expected apiVersion %s and kind %s, got %q and %q",
			path, v1alpha1.APIVersion, kind, meta.APIVersion, meta.Kind)
	}
	if err := yaml.UnmarshalStrict(data, into); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// Resolve validates a cluster and gives each of its nodes the hardware of its
// profile. Profiles are keyed by the value of the profile field of the nodes.
func Resolve(cluster v1alpha1.Cluster, profiles map[string]v1alpha1.NodeProfile) (Cluster, error) {
	if !dnsLabel.MatchString(cluster.Name) {
		return Cluster{}, fmt.Errorf("cluster name %q is not a DNS label of at most 32 characters", cluster.Name)
	}
	if len(cluster.Nodes) == 0 || len(cluster.Nodes) > MaxNodes {
		return Cluster{}, fmt.Errorf("cluster %s: expected 1 to %d nodes, got %d", cluster.Name, MaxNodes, len(cluster.Nodes))
	}
	resolved := Cluster{Name: cluster.Name}
	names := map[string]bool{}
	controlPlanes, rdmaNICs := 0, 0
	for i, node := range cluster.Nodes {
		if !dnsLabel.MatchString(node.Name) {
			return Cluster{}, fmt.Errorf("node name %q is not a DNS label of at most 32 characters", node.Name)
		}
		if names[node.Name] {
			return Cluster{}, fmt.Errorf("node %s: defined twice", node.Name)
		}
		names[node.Name] = true
		switch node.Role {
		case v1alpha1.RoleControlPlane:
			controlPlanes++
		case v1alpha1.RoleWorker:
		default:
			return Cluster{}, fmt.Errorf("node %s: role %q is not %s or %s", node.Name, node.Role, v1alpha1.RoleControlPlane, v1alpha1.RoleWorker)
		}
		profile, ok := profiles[node.Profile]
		if !ok {
			return Cluster{}, fmt.Errorf("node %s: no profile %q", node.Name, node.Profile)
		}
		resolvedNode, err := resolveNode(node, i+1, profile)
		if err != nil {
			return Cluster{}, fmt.Errorf("node %s, profile %s: %w", node.Name, node.Profile, err)
		}
		rdmaNICs += len(resolvedNode.Devices(v1alpha1.DeviceTypeRDMANIC))
		resolved.Nodes = append(resolved.Nodes, resolvedNode)
	}
	if controlPlanes != 1 {
		return Cluster{}, fmt.Errorf("cluster %s: expected 1 node with role %s, got %d", cluster.Name, v1alpha1.RoleControlPlane, controlPlanes)
	}
	if rdmaNICs > MaxRDMANICs {
		return Cluster{}, fmt.Errorf("cluster %s: expected at most %d devices of type %s, got %d", cluster.Name, MaxRDMANICs, v1alpha1.DeviceTypeRDMANIC, rdmaNICs)
	}
	return resolved, nil
}

func resolveNode(node v1alpha1.Node, index int, profile v1alpha1.NodeProfile) (Node, error) {
	if !dnsLabel.MatchString(profile.Name) {
		return Node{}, fmt.Errorf("profile name %q is not a DNS label of at most 32 characters", profile.Name)
	}
	if len(profile.NUMANodes) == 0 {
		return Node{}, fmt.Errorf("expected at least 1 NUMA node")
	}
	resolved := Node{Name: node.Name, Role: node.Role, Index: index, Profile: profile.Name}
	names := map[string]bool{}
	deviceIndex := 0
	for i, numa := range profile.NUMANodes {
		if numa.CPUs < 1 {
			return Node{}, fmt.Errorf("NUMA node %d: expected at least 1 CPU, got %d", i, numa.CPUs)
		}
		memory, err := ParseSize(numa.Memory)
		if err != nil {
			return Node{}, fmt.Errorf("NUMA node %d: memory: %w", i, err)
		}
		resolved.NUMANodes = append(resolved.NUMANodes, NUMANode{CPUs: numa.CPUs, MemoryMiB: memory})
		for _, root := range numa.PCIeRoots {
			if len(root.Devices) == 0 || len(root.Devices) > MaxDevicesPerPCIeRoot {
				return Node{}, fmt.Errorf("NUMA node %d: expected 1 to %d devices in a PCIe root, got %d", i, MaxDevicesPerPCIeRoot, len(root.Devices))
			}
			resolvedRoot := PCIeRoot{NUMANode: i}
			for _, device := range root.Devices {
				if names[device.Name] {
					return Node{}, fmt.Errorf("device %s: defined twice", device.Name)
				}
				names[device.Name] = true
				deviceIndex++
				resolvedDevice, err := resolveDevice(device, index, deviceIndex)
				if err != nil {
					return Node{}, fmt.Errorf("device %q: %w", device.Name, err)
				}
				resolvedRoot.Devices = append(resolvedRoot.Devices, resolvedDevice)
			}
			resolved.PCIeRoots = append(resolved.PCIeRoots, resolvedRoot)
		}
	}
	if len(resolved.PCIeRoots) > MaxPCIeRoots {
		return Node{}, fmt.Errorf("expected at most %d PCIe roots, got %d", MaxPCIeRoots, len(resolved.PCIeRoots))
	}
	return resolved, nil
}

func resolveDevice(device v1alpha1.Device, nodeIndex, deviceIndex int) (Device, error) {
	if !dnsLabel.MatchString(device.Name) {
		return Device{}, fmt.Errorf("the name is not a DNS label of at most 32 characters")
	}
	resolved := Device{Name: device.Name, Type: device.Type}
	if (device.SRIOVNIC != nil) != (device.Type == v1alpha1.DeviceTypeSRIOVNIC) {
		return Device{}, fmt.Errorf("sriovNIC must be set for the type %s and only for it", v1alpha1.DeviceTypeSRIOVNIC)
	}
	if (device.NVMe != nil) != (device.Type == v1alpha1.DeviceTypeNVMe) {
		return Device{}, fmt.Errorf("nvme must be set for the type %s and only for it", v1alpha1.DeviceTypeNVMe)
	}
	switch device.Type {
	case v1alpha1.DeviceTypeSRIOVNIC:
		if !dnsLabel.MatchString(device.SRIOVNIC.Network) {
			return Device{}, fmt.Errorf("network %q is not a DNS label of at most 32 characters", device.SRIOVNIC.Network)
		}
		if device.SRIOVNIC.VFs < 0 || device.SRIOVNIC.VFs > MaxVFs {
			return Device{}, fmt.Errorf("expected 0 to %d VFs, got %d", MaxVFs, device.SRIOVNIC.VFs)
		}
		resolved.Network = device.SRIOVNIC.Network
		resolved.VFs = device.SRIOVNIC.VFs
		resolved.MAC = DeviceMAC(nodeIndex, deviceIndex, 0)
	case v1alpha1.DeviceTypeRDMANIC:
		resolved.MAC = DeviceMAC(nodeIndex, deviceIndex, 0)
	case v1alpha1.DeviceTypeNVMe:
		size, err := ParseSize(device.NVMe.Size)
		if err != nil {
			return Device{}, fmt.Errorf("size: %w", err)
		}
		resolved.SizeMiB = size
		resolved.Serial = fmt.Sprintf("lab-%d-%d", nodeIndex, deviceIndex)
	default:
		return Device{}, fmt.Errorf("type %q is not %s, %s or %s", device.Type,
			v1alpha1.DeviceTypeSRIOVNIC, v1alpha1.DeviceTypeRDMANIC, v1alpha1.DeviceTypeNVMe)
	}
	return resolved, nil
}

// DeviceMAC is the MAC address of a function of a device of a node: function
// 0 is the device itself, function N its virtual function N-1.
func DeviceMAC(nodeIndex, deviceIndex, function int) string {
	return fmt.Sprintf("52:54:00:%02x:%02x:%02x", nodeIndex, deviceIndex, function)
}

// ManagementMAC is the MAC address of the NIC a node reaches the host and
// the Internet with.
func ManagementMAC(nodeIndex int) string {
	return fmt.Sprintf("52:54:00:%02x:00:01", nodeIndex)
}

// ClusterMAC is the MAC address of the NIC a node reaches the other nodes
// with, and ClusterIP its address there.
func ClusterMAC(nodeIndex int) string {
	return fmt.Sprintf("52:54:00:%02x:00:02", nodeIndex)
}

// ClusterIP is the address of a node on the network between the nodes.
func ClusterIP(nodeIndex int) string {
	return fmt.Sprintf("192.168.100.%d", nodeIndex)
}

// LinkLocalAddress is the IPv6 link-local address the kernel derives from a
// MAC address. It is the default RoCE address (GID) of an RDMA NIC.
func LinkLocalAddress(mac string) (string, error) {
	hardware, err := net.ParseMAC(mac)
	if err != nil || len(hardware) != 6 {
		return "", fmt.Errorf("%q is not a MAC address", mac)
	}
	// The interface identifier is the MAC address with its universal/local
	// bit flipped and ff:fe in its middle.
	address := [16]byte{0: 0xfe, 1: 0x80, 8: hardware[0] ^ 2, 9: hardware[1], 10: hardware[2], 11: 0xff, 12: 0xfe, 13: hardware[3], 14: hardware[4], 15: hardware[5]}
	return netip.AddrFrom16(address).String(), nil
}

// ParseSize converts a number with a Mi or Gi suffix into mebibytes.
func ParseSize(size string) (int, error) {
	factor := 0
	switch {
	case strings.HasSuffix(size, "Mi"):
		factor = 1
	case strings.HasSuffix(size, "Gi"):
		factor = 1024
	default:
		return 0, fmt.Errorf("%q is not a number with a Mi or Gi suffix", size)
	}
	value, err := strconv.Atoi(size[:len(size)-2])
	if err != nil || value < 1 {
		return 0, fmt.Errorf("%q is not a positive number with a Mi or Gi suffix", size)
	}
	return value * factor, nil
}

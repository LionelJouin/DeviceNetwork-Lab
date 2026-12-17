// Package v1alpha1 is the configuration API of the lab: a Cluster is a list
// of nodes, and each node gets its hardware from a NodeProfile.
package v1alpha1

const (
	// APIVersion is the apiVersion of every kind of this package.
	APIVersion = "lab.devicenetwork.io/v1alpha1"

	KindCluster     = "Cluster"
	KindNodeProfile = "NodeProfile"
)

// TypeMeta identifies the kind of a configuration file.
type TypeMeta struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
}

// Cluster is a Kubernetes cluster made of virtual machines.
type Cluster struct {
	TypeMeta `json:",inline"`

	// Name of the cluster. It is a DNS label.
	Name string `json:"name"`

	// Nodes of the cluster. Exactly one has the ControlPlane role.
	Nodes []Node `json:"nodes"`
}

// Role is what a node does in the cluster.
type Role string

const (
	// RoleControlPlane runs the Kubernetes control plane. It also runs Pods.
	RoleControlPlane Role = "ControlPlane"
	// RoleWorker only runs Pods.
	RoleWorker Role = "Worker"
)

// Node is one virtual machine of a Cluster.
type Node struct {
	// Name of the node, and of its Kubernetes Node. It is a DNS label.
	Name string `json:"name"`

	// Role of the node.
	Role Role `json:"role"`

	// Profile is the path of the NodeProfile file describing the hardware of
	// the node, relative to the Cluster file.
	Profile string `json:"profile"`
}

// NodeProfile is the hardware of a node. Several nodes can share a profile.
type NodeProfile struct {
	TypeMeta `json:",inline"`

	// Name of the profile. It is a DNS label, and the value of the
	// lab.devicenetwork.io/profile label of the Kubernetes Nodes using it.
	Name string `json:"name"`

	// NUMANodes are the NUMA nodes of the machine, at least one. The CPUs and
	// the memory of the machine are the sum of theirs.
	NUMANodes []NUMANode `json:"numaNodes"`
}

// NUMANode is a set of CPUs and memory, and the PCIe roots close to them.
type NUMANode struct {
	// CPUs is the number of CPUs of the NUMA node.
	CPUs int `json:"cpus"`

	// Memory of the NUMA node, as a number with a Mi or Gi suffix.
	Memory string `json:"memory"`

	// PCIeRoots are the PCIe host bridges attached to the NUMA node. The
	// devices of a root report this NUMA node, and share a PCIe root.
	PCIeRoots []PCIeRoot `json:"pcieRoots,omitempty"`
}

// PCIeRoot is a PCIe host bridge and the devices below it.
type PCIeRoot struct {
	// Devices plugged below the root, each in its own root port.
	Devices []Device `json:"devices"`
}

// DeviceType is a kind of emulated device.
type DeviceType string

const (
	// DeviceTypeSRIOVNIC is an Ethernet NIC with SR-IOV (an emulated Intel
	// 82576, igb driver).
	DeviceTypeSRIOVNIC DeviceType = "SRIOVNIC"
	// DeviceTypeRDMANIC is an RDMA NIC (an emulated AMD Pensando NIC served
	// by rocm-ernic, ionic and ionic_rdma drivers). The RDMA NICs of a
	// cluster reach each other; their netdevs carry no Ethernet.
	DeviceTypeRDMANIC DeviceType = "RDMANIC"
	// DeviceTypeNVMe is an NVMe drive.
	DeviceTypeNVMe DeviceType = "NVMe"
)

// Device is one emulated PCIe device. Only the field matching Type is set.
type Device struct {
	// Name of the device, unique in the profile. It is a DNS label.
	Name string `json:"name"`

	// Type of the device.
	Type DeviceType `json:"type"`

	// SRIOVNIC configures a device of type SRIOVNIC.
	SRIOVNIC *SRIOVNIC `json:"sriovNIC,omitempty"`

	// NVMe configures a device of type NVMe.
	NVMe *NVMe `json:"nvme,omitempty"`
}

// SRIOVNIC is the configuration of an SR-IOV NIC.
type SRIOVNIC struct {
	// Network is the name of the Ethernet segment the NIC is plugged in. The
	// NICs of a cluster with the same network reach each other.
	Network string `json:"network"`

	// VFs is the number of virtual functions created on the NIC, 0 to 7.
	VFs int `json:"vfs,omitempty"`
}

// NVMe is the configuration of an NVMe drive.
type NVMe struct {
	// Size of the drive, as a number with a Mi or Gi suffix.
	Size string `json:"size"`
}

// Package versions pins everything the lab downloads.
package versions

const (
	// FedoraImage is the cloud image the node image is built from, and
	// FedoraImagesURL the directory holding it and its checksum file.
	FedoraImage     = "Fedora-Cloud-Base-Generic-45-1.4.x86_64.qcow2"
	FedoraChecksums = "Fedora-Cloud-45-1.4-x86_64-CHECKSUM"
	FedoraImagesURL = "https://dl.fedoraproject.org/pub/fedora/linux/releases/45/Cloud/x86_64/images"

	// K3s is the Kubernetes distribution of the nodes.
	K3s = "v1.37.3+k3s1"

	// RocmErnicCommit is the commit rocm-ernic is built from. Only a moving
	// "nightly" release is published, whose packages are named after their
	// commit: when a newer nightly replaces this one, the download fails
	// until the pin is updated.
	RocmErnicCommit     = "277327c57e85db5559846ddd91561bbdd99bba9d"
	RocmErnicReleaseURL = "https://github.com/ROCm/rocm-ernic/releases/download/nightly"
)

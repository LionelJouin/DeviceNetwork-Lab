// Package qemu turns a node into a QEMU command line, and talks to the
// running machines.
package qemu

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/digitalocean/go-qemu/qmp"

	"github.com/lioneljouin/devicenetwork-lab/pkg/apis/v1alpha1"
	"github.com/lioneljouin/devicenetwork-lab/pkg/config"
)

// Machine is a node and what its virtual machine is plugged in.
type Machine struct {
	Node config.Node
	// Dir holds the state of the machine: its PID, sockets, logs and drives.
	Dir string
	// Disk is the system drive, and SeedDir the directory of the cloud-init
	// files.
	Disk    string
	SeedDir string
	// SSHPort and APIPort are the ports of the host forwarded to the SSH
	// server and to the Kubernetes API server of the node. No port is
	// forwarded to the API server when APIPort is 0.
	SSHPort int
	APIPort int
	// ClusterSocket is the socket of the switch between the nodes. The
	// machine has no NIC there when it is empty.
	ClusterSocket string
	// NetworkSockets are the sockets of the switches of the networks of the
	// SR-IOV NICs, by network.
	NetworkSockets map[string]string
}

// PIDFile is the file QEMU writes its PID in.
func PIDFile(dir string) string { return filepath.Join(dir, "qemu.pid") }

// QMPSocket is the socket QEMU is controlled with.
func QMPSocket(dir string) string { return filepath.Join(dir, "qmp.sock") }

// SerialLog is the file holding the console of the machine.
func SerialLog(dir string) string { return filepath.Join(dir, "serial.log") }

// RDMASocket is the socket rocm-ernic serves an RDMA NIC on.
func RDMASocket(dir, device string) string { return filepath.Join(dir, "rdma-"+device+".sock") }

// NVMeImage is the image of an NVMe drive.
func NVMeImage(dir, device string) string { return filepath.Join(dir, "nvme-"+device+".qcow2") }

// Args is the command line of the virtual machine of a node.
func Args(m Machine) []string {
	node := m.Node
	args := []string{
		"-name", node.Name,
		"-machine", "q35,accel=kvm",
		"-cpu", "host",
		"-smp", fmt.Sprint(node.CPUs()),
		"-m", fmt.Sprintf("%dM", node.MemoryMiB()),
		"-display", "none",
		"-daemonize",
		"-pidfile", PIDFile(m.Dir),
		"-qmp", "unix:" + QMPSocket(m.Dir) + ",server=on,wait=off",
		"-serial", "file:" + SerialLog(m.Dir),
		// Every device names its bus: QEMU would otherwise plug some of them
		// into the PCIe roots of the node, which only take root ports.
		"-device", "virtio-rng-pci,bus=pcie.0",
		"-drive", "file=" + m.Disk + ",if=none,id=system,format=qcow2",
		"-device", "virtio-blk-pci,drive=system,bus=pcie.0",
		// cloud-init reads its files from a FAT drive labelled cidata.
		"-drive", "file.driver=vvfat,file.dir=" + m.SeedDir + ",file.label=cidata,format=raw,if=none,id=seed,readonly=on",
		"-device", "virtio-blk-pci,drive=seed,bus=pcie.0",
	}

	firstCPU := 0
	for i, numa := range node.NUMANodes {
		args = append(args,
			// The memory is shared: rocm-ernic reads and writes it.
			"-object", fmt.Sprintf("memory-backend-memfd,id=mem%d,share=on,size=%dM", i, numa.MemoryMiB),
			"-numa", fmt.Sprintf("node,nodeid=%d,cpus=%d-%d,memdev=mem%d", i, firstCPU, firstCPU+numa.CPUs-1, i),
		)
		firstCPU += numa.CPUs
	}

	forwards := fmt.Sprintf("hostfwd=tcp:127.0.0.1:%d-:22", m.SSHPort)
	if m.APIPort != 0 {
		forwards += fmt.Sprintf(",hostfwd=tcp:127.0.0.1:%d-:6443", m.APIPort)
	}
	args = append(args,
		"-netdev", "user,id=management,"+forwards,
		"-device", "virtio-net-pci,netdev=management,bus=pcie.0,mac="+config.ManagementMAC(node.Index),
	)
	if m.ClusterSocket != "" {
		args = append(args,
			"-netdev", streamNetdev("cluster", m.ClusterSocket),
			"-device", "virtio-net-pci,netdev=cluster,bus=pcie.0,mac="+config.ClusterMAC(node.Index),
		)
	}

	for i, root := range node.PCIeRoots {
		rootID := fmt.Sprintf("root%d", i)
		args = append(args, "-device", fmt.Sprintf("pxb-pcie,id=%s,bus_nr=%d,bus=pcie.0,numa_node=%d",
			rootID, RootBus(i), root.NUMANode))
		for j, device := range root.Devices {
			portID := fmt.Sprintf("%sport%d", rootID, j)
			args = append(args, "-device", fmt.Sprintf("pcie-root-port,id=%s,bus=%s,chassis=%d",
				portID, rootID, i*config.BusNumbersPerPCIeRoot+j+1))
			args = append(args, deviceArgs(m, device, portID)...)
		}
	}
	return args
}

// RootBus is the PCI bus number of a PCIe root of a node.
func RootBus(root int) int {
	return (root + 1) * config.BusNumbersPerPCIeRoot
}

func deviceArgs(m Machine, device config.Device, bus string) []string {
	switch device.Type {
	case v1alpha1.DeviceTypeSRIOVNIC:
		return []string{
			"-netdev", streamNetdev("net-"+device.Name, m.NetworkSockets[device.Network]),
			"-device", fmt.Sprintf("igb,id=%s,bus=%s,netdev=net-%s,mac=%s", device.Name, bus, device.Name, device.MAC),
		}
	case v1alpha1.DeviceTypeRDMANIC:
		// The socket is an object: only the JSON form of -device takes it.
		spec, _ := json.Marshal(map[string]any{
			"driver": "vfio-user-pci",
			"id":     device.Name,
			"bus":    bus,
			"socket": map[string]string{"type": "unix", "path": RDMASocket(m.Dir, device.Name)},
		})
		return []string{"-device", string(spec)}
	case v1alpha1.DeviceTypeNVMe:
		return []string{
			"-drive", fmt.Sprintf("file=%s,if=none,id=drive-%s,format=qcow2", NVMeImage(m.Dir, device.Name), device.Name),
			"-device", fmt.Sprintf("nvme,id=%s,bus=%s,drive=drive-%s,serial=%s", device.Name, bus, device.Name, device.Serial),
		}
	}
	return nil
}

func streamNetdev(id, socket string) string {
	return fmt.Sprintf("stream,id=%s,server=off,addr.type=unix,addr.path=%s,reconnect-ms=1000", id, socket)
}

// Quit stops a machine at once.
func Quit(dir string) error {
	_, err := run(dir, "quit")
	return err
}

// Status is the state of a machine, such as "running".
func Status(dir string) (string, error) {
	raw, err := run(dir, "query-status")
	if err != nil {
		return "", err
	}
	var response struct {
		Return struct {
			Status string `json:"status"`
		} `json:"return"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return "", err
	}
	return response.Return.Status, nil
}

func run(dir, command string) ([]byte, error) {
	monitor, err := qmp.NewSocketMonitor("unix", QMPSocket(dir), 5*time.Second)
	if err != nil {
		return nil, err
	}
	if err := monitor.Connect(); err != nil {
		return nil, err
	}
	defer func() { _ = monitor.Disconnect() }()
	raw, err := monitor.Run([]byte(`{"execute":"` + command + `"}`))
	// QEMU closes the connection when it quits, before or after it answers.
	if err != nil && command == "quit" && strings.Contains(err.Error(), "EOF") {
		return nil, nil
	}
	return raw, err
}

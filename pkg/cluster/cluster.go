// Package cluster creates and deletes the clusters of the lab: virtual
// machines with the hardware of their profiles, running Kubernetes.
package cluster

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lioneljouin/devicenetwork-lab/pkg/apis/v1alpha1"
	"github.com/lioneljouin/devicenetwork-lab/pkg/config"
	"github.com/lioneljouin/devicenetwork-lab/pkg/host"
	"github.com/lioneljouin/devicenetwork-lab/pkg/qemu"
)

//go:embed guest/devices.sh
var devicesScript string

// ProfileLabel is the label of a Kubernetes Node holding the name of the
// profile of its node.
const ProfileLabel = "lab.devicenetwork.io/profile"

// maxSocketPath is the longest path of a Unix socket.
const maxSocketPath = 107

// State is a cluster and the ports of the host its nodes are reached on.
type State struct {
	Cluster config.Cluster `json:"cluster"`
	// SSHPorts are the ports forwarded to the SSH server of each node.
	SSHPorts map[string]int `json:"sshPorts"`
	// APIPort is the port forwarded to the Kubernetes API server.
	APIPort int `json:"apiPort"`
}

// Dir is the directory holding the state of a cluster.
func Dir(name string) (string, error) {
	state, err := host.StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(state, "clusters", name), nil
}

// Kubeconfig is the kubeconfig file of a cluster.
func Kubeconfig(name string) (string, error) {
	dir, err := Dir(name)
	return filepath.Join(dir, "kubeconfig"), err
}

// Get returns the state of a cluster.
func Get(name string) (State, error) {
	dir, err := Dir(name)
	if err != nil {
		return State{}, err
	}
	content, err := os.ReadFile(filepath.Join(dir, "cluster.json"))
	if errors.Is(err, os.ErrNotExist) {
		return State{}, fmt.Errorf("no cluster %q", name)
	}
	if err != nil {
		return State{}, err
	}
	var state State
	return state, json.Unmarshal(content, &state)
}

// List returns the names of the clusters.
func List() ([]string, error) {
	state, err := host.StateDir()
	if err != nil {
		return nil, err
	}
	paths, err := filepath.Glob(filepath.Join(state, "clusters", "*", "cluster.json"))
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(paths))
	for _, path := range paths {
		names = append(names, filepath.Base(filepath.Dir(path)))
	}
	sort.Strings(names)
	return names, nil
}

// NodeStatus is the state of the virtual machine of a node, such as
// "running", or "stopped" when it has none.
func NodeStatus(cluster, node string) string {
	dir, err := Dir(cluster)
	if err != nil {
		return "unknown"
	}
	status, err := qemu.Status(filepath.Join(dir, node))
	if err != nil {
		return "stopped"
	}
	return status
}

// Delete stops the machines of a cluster and deletes its state.
func Delete(name string) error {
	state, err := Get(name)
	if err != nil {
		return err
	}
	dir, err := Dir(name)
	if err != nil {
		return err
	}
	var errs []error
	for _, node := range state.Cluster.Nodes {
		nodeDir := filepath.Join(dir, node.Name)
		if running(qemu.PIDFile(nodeDir)) {
			_ = qemu.Quit(nodeDir)
		}
		errs = append(errs, stopProcesses(nodeDir))
	}
	errs = append(errs, stopProcesses(dir))
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// SSH runs a command in a node, or a shell without one, on the terminal of
// the caller.
func SSH(ctx context.Context, cluster, node string, command []string) error {
	state, err := Get(cluster)
	if err != nil {
		return err
	}
	target, err := state.target(node)
	if err != nil {
		return err
	}
	return target.interactive(ctx, command)
}

func (s State) target(node string) (sshTarget, error) {
	port, ok := s.SSHPorts[node]
	if !ok {
		return sshTarget{}, fmt.Errorf("no node %q in the cluster %s", node, s.Cluster.Name)
	}
	dir, err := Dir(s.Cluster.Name)
	return sshTarget{key: filepath.Join(dir, "id_ed25519"), port: port}, err
}

// Create starts a cluster and returns once its Kubernetes Nodes are ready.
// A cluster that failed to start is left as it is, to be looked at; it has
// to be deleted before it is created again.
func Create(ctx context.Context, cluster config.Cluster, out io.Writer) error {
	rdmaNICs := 0
	for _, node := range cluster.Nodes {
		rdmaNICs += len(node.Devices(v1alpha1.DeviceTypeRDMANIC))
	}
	if err := checkHost(ctx, rdmaNICs > 0); err != nil {
		return err
	}
	dir, err := Dir(cluster.Name)
	if err != nil {
		return err
	}
	if _, err := os.Stat(dir); err == nil {
		return fmt.Errorf("the cluster %s already exists", cluster.Name)
	}
	for _, node := range cluster.Nodes {
		for _, device := range node.Devices(v1alpha1.DeviceTypeRDMANIC) {
			if path := qemu.RDMASocket(filepath.Join(dir, node.Name), device.Name); len(path) > maxSocketPath {
				return fmt.Errorf("node %s, device %s: the path of its Unix socket is longer than %d characters: %s",
					node.Name, device.Name, maxSocketPath, path)
			}
		}
	}

	image, err := nodeImage(ctx, out)
	if err != nil {
		return err
	}
	ernic := ""
	if rdmaNICs > 0 {
		if ernic, err = rocmErnic(ctx, out); err != nil {
			return err
		}
	}

	fmt.Fprintf(out, "Creating the cluster %s\n", cluster.Name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	state := State{Cluster: cluster, SSHPorts: map[string]int{}}
	if state.APIPort, err = host.FreePort(); err != nil {
		return err
	}
	for _, node := range cluster.Nodes {
		if state.SSHPorts[node.Name], err = host.FreePort(); err != nil {
			return err
		}
	}
	content, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "cluster.json"), content, 0o644); err != nil {
		return err
	}
	publicKey, err := generateKey(ctx, filepath.Join(dir, "id_ed25519"))
	if err != nil {
		return err
	}

	// One switch for the network between the nodes, and one for each network
	// of the SR-IOV NICs.
	clusterSocket := filepath.Join(dir, "cluster.sock")
	networkSockets := map[string]string{}
	sockets := []string{clusterSocket}
	for _, network := range cluster.Networks() {
		networkSockets[network] = filepath.Join(dir, "network-"+network+".sock")
		sockets = append(sockets, networkSockets[network])
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if err := startProcess(dir, "switch", nil, self, append([]string{"switch"}, sockets...)...); err != nil {
		return err
	}
	if err := waitSockets(ctx, sockets...); err != nil {
		return fmt.Errorf("the switch did not start (see %s): %w", filepath.Join(dir, "switch.log"), err)
	}

	fmt.Fprintf(out, "Starting %d nodes\n", len(cluster.Nodes))
	for _, node := range cluster.Nodes {
		if err := os.MkdirAll(filepath.Join(dir, node.Name), 0o755); err != nil {
			return err
		}
	}
	if rdmaNICs > 0 {
		// The servers of the RDMA NICs run in their own user and network
		// namespace, where they get TAP devices without being root.
		if _, err := host.Run(ctx, nil, "unshare", "--user", "--map-root-user", "--net", self, "rdma-fabric", cluster.Name, ernic); err != nil {
			return fmt.Errorf("failed to start the RDMA NICs: %w", err)
		}
	}
	for _, node := range cluster.Nodes {
		nodeDir := filepath.Join(dir, node.Name)
		for _, device := range node.Devices(v1alpha1.DeviceTypeNVMe) {
			if _, err := host.Run(ctx, nil, "qemu-img", "create", "-q", "-f", "qcow2",
				qemu.NVMeImage(nodeDir, device.Name), fmt.Sprintf("%dM", device.SizeMiB)); err != nil {
				return err
			}
		}
		disk := filepath.Join(nodeDir, "disk.qcow2")
		if _, err := host.Run(ctx, nil, "qemu-img", "create", "-q", "-f", "qcow2", "-F", "qcow2", "-b", image, disk); err != nil {
			return err
		}
		seed := filepath.Join(nodeDir, "seed")
		if err := writeSeed(seed, cluster.Name+"-"+node.Name, node.Name, publicKey, node, true); err != nil {
			return err
		}
		machine := qemu.Machine{
			Node: node, Dir: nodeDir, Disk: disk, SeedDir: seed,
			SSHPort: state.SSHPorts[node.Name], ClusterSocket: clusterSocket, NetworkSockets: networkSockets,
		}
		if node.Role == v1alpha1.RoleControlPlane {
			machine.APIPort = state.APIPort
		}
		if err := startMachine(ctx, machine); err != nil {
			return fmt.Errorf("node %s: %w", node.Name, err)
		}
	}

	fmt.Fprintln(out, "Setting up the devices of the nodes")
	if err := state.onEachNode(cluster.Nodes, func(node config.Node, target sshTarget) error {
		if err := target.wait(ctx); err != nil {
			return fmt.Errorf("the machine did not start (see %s): %w", qemu.SerialLog(filepath.Join(dir, node.Name)), err)
		}
		_, err := target.script(ctx, installDevicesScript(node))
		return err
	}); err != nil {
		return err
	}

	fmt.Fprintln(out, "Starting Kubernetes")
	token, err := randomToken()
	if err != nil {
		return err
	}
	controlPlane := cluster.ControlPlane()
	var workers []config.Node
	for _, node := range cluster.Nodes {
		if node.Role == v1alpha1.RoleWorker {
			workers = append(workers, node)
		}
	}
	controlPlaneTarget, err := state.target(controlPlane.Name)
	if err != nil {
		return err
	}
	if _, err := controlPlaneTarget.script(ctx, k3sScript(controlPlane, controlPlane, token)); err != nil {
		return fmt.Errorf("node %s: %w", controlPlane.Name, err)
	}
	if err := poll(ctx, 3*time.Minute, func() error {
		_, err := controlPlaneTarget.run(ctx, nil, "k3s kubectl get --raw /readyz")
		return err
	}); err != nil {
		return fmt.Errorf("the Kubernetes API server did not start: %w", err)
	}
	if err := state.onEachNode(workers, func(node config.Node, target sshTarget) error {
		_, err := target.script(ctx, k3sScript(node, controlPlane, token))
		return err
	}); err != nil {
		return err
	}
	if err := poll(ctx, 5*time.Minute, func() error {
		ready, err := controlPlaneTarget.run(ctx, nil,
			`k3s kubectl get nodes -o jsonpath='{range .items[*]}{.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}'`)
		if err != nil {
			return err
		}
		if got := strings.Count(ready, "True"); got != len(cluster.Nodes) {
			return fmt.Errorf("%d of %d Kubernetes Nodes are ready", got, len(cluster.Nodes))
		}
		return nil
	}); err != nil {
		return err
	}

	kubeconfig, err := controlPlaneTarget.run(ctx, nil, "cat /etc/rancher/k3s/k3s.yaml")
	if err != nil {
		return err
	}
	kubeconfig = strings.ReplaceAll(kubeconfig, "127.0.0.1:6443", fmt.Sprintf("127.0.0.1:%d", state.APIPort))
	kubeconfig = strings.ReplaceAll(kubeconfig, "default", "dnlab-"+cluster.Name)
	path, err := Kubeconfig(cluster.Name)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(kubeconfig), 0o600); err != nil {
		return err
	}
	fmt.Fprintf(out, "The cluster %s is ready:\n  export KUBECONFIG=%s\n", cluster.Name, path)
	return nil
}

// onEachNode calls do for each node at the same time, and fails with the
// errors of all of them.
func (s State) onEachNode(nodes []config.Node, do func(config.Node, sshTarget) error) error {
	errs := make([]error, len(nodes))
	var wg sync.WaitGroup
	for i, node := range nodes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			target, err := s.target(node.Name)
			if err == nil {
				err = do(node, target)
			}
			if err != nil {
				errs[i] = fmt.Errorf("node %s: %w", node.Name, err)
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

// checkHost fails if the host cannot run a cluster.
func checkHost(ctx context.Context, rdma bool) error {
	commands := []string{"qemu-system-x86_64", "qemu-img", "ssh", "ssh-keygen"}
	if rdma {
		commands = append(commands, "ar", "tar", "unshare", "ip")
	}
	if err := host.CheckCommands(commands...); err != nil {
		return err
	}
	kvm, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("KVM is required: %w", err)
	}
	kvm.Close()
	if rdma {
		devices, err := host.Run(ctx, nil, "qemu-system-x86_64", "-device", "help")
		if err != nil {
			return err
		}
		if !strings.Contains(devices, `"vfio-user-pci"`) {
			return fmt.Errorf("this QEMU has no vfio-user-pci device, which the RDMA NICs need: QEMU 10.1 or later is required")
		}
	}
	return nil
}

// installDevicesScript is the script installing, in a node, the script that
// sets up its devices at each boot, and running it once.
func installDevicesScript(node config.Node) string {
	return fmt.Sprintf(`set -euo pipefail
cat > /usr/local/sbin/lab-devices <<'LAB_DEVICES'
%sLAB_DEVICES
chmod +x /usr/local/sbin/lab-devices
systemctl enable -q lab-devices
systemctl start lab-devices || { journalctl -u lab-devices --no-pager -o cat | tail -5 >&2; exit 1; }
`, DevicesScript(node))
}

// DevicesScript is the script that sets up the devices of a node: the
// functions of the lab, called once for each NUMA node and device of the
// profile of the node.
func DevicesScript(node config.Node) string {
	script := &strings.Builder{}
	script.WriteString(devicesScript)
	for i, numa := range node.NUMANodes {
		fmt.Fprintf(script, "numa_node %d %d\n", i, numa.CPUs)
	}
	if len(node.Devices(v1alpha1.DeviceTypeRDMANIC)) > 0 {
		script.WriteString("rdma_exclusive\n")
	}
	deviceIndex := 0
	for i, root := range node.PCIeRoots {
		topology := fmt.Sprintf("%d %02x", root.NUMANode, qemu.RootBus(i))
		for _, device := range root.Devices {
			deviceIndex++
			switch device.Type {
			case v1alpha1.DeviceTypeSRIOVNIC:
				fmt.Fprintf(script, "sriov_nic %s %s", device.MAC, topology)
				for vf := 1; vf <= device.VFs; vf++ {
					fmt.Fprintf(script, " %s", config.DeviceMAC(node.Index, deviceIndex, vf))
				}
				script.WriteString("\n")
			case v1alpha1.DeviceTypeRDMANIC:
				fmt.Fprintf(script, "rdma_nic %s %s\n", device.MAC, topology)
			case v1alpha1.DeviceTypeNVMe:
				fmt.Fprintf(script, "nvme_drive %s %s %d\n", device.Serial, topology, device.SizeMiB)
			}
		}
	}
	script.WriteString("rdma_devices\n")
	return script.String()
}

// k3sScript is the script starting Kubernetes in a node: the server in the
// control plane node, an agent joining it in the others. The nodes reach
// each other on their cluster NIC: the management NIC has the same address
// in every node.
func k3sScript(node, controlPlane config.Node, token string) string {
	args := fmt.Sprintf("--node-name %s --node-ip %s --flannel-iface cluster --node-label %s=%s",
		node.Name, config.ClusterIP(node.Index), ProfileLabel, node.Profile)
	env := "K3S_TOKEN=" + token
	if node.Role == v1alpha1.RoleControlPlane {
		args = "server " + args + " --advertise-address " + config.ClusterIP(node.Index) +
			" --tls-san 127.0.0.1 --write-kubeconfig-mode 644 --disable traefik --disable servicelb --disable metrics-server"
	} else {
		args = "agent " + args
		env += fmt.Sprintf(" K3S_URL=https://%s:6443", config.ClusterIP(controlPlane.Index))
	}
	return fmt.Sprintf("%s INSTALL_K3S_SKIP_DOWNLOAD=true INSTALL_K3S_SKIP_SELINUX_RPM=true INSTALL_K3S_EXEC='%s' sh /usr/local/bin/k3s-install.sh > /dev/null\n", env, args)
}

func randomToken() (string, error) {
	token := make([]byte, 16)
	if _, err := rand.Read(token); err != nil {
		return "", err
	}
	return hex.EncodeToString(token), nil
}

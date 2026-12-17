package cluster

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/lioneljouin/devicenetwork-lab/pkg/apis/v1alpha1"
	"github.com/lioneljouin/devicenetwork-lab/pkg/config"
	"github.com/lioneljouin/devicenetwork-lab/pkg/host"
	"github.com/lioneljouin/devicenetwork-lab/pkg/qemu"
	"github.com/lioneljouin/devicenetwork-lab/pkg/versions"
)

// rocmErnic returns the rocm-ernic server, downloading it if this version of
// it is not in the cache. The binary loads its bundled libvfio-user from
// ../lib relative to itself, so both are unpacked from the release package
// side by side.
func rocmErnic(ctx context.Context, out io.Writer) (string, error) {
	cache, err := host.CacheDir()
	if err != nil {
		return "", err
	}
	commit := versions.RocmErnicCommit[:7]
	dir := filepath.Join(cache, "rocm-ernic", commit)
	binary := filepath.Join(dir, "bin", "rocm-ernic")
	if _, err := os.Stat(binary); err == nil {
		return binary, nil
	}

	fmt.Fprintf(out, "Downloading rocm-ernic %s\n", commit)
	checksums, err := host.Fetch(ctx, versions.RocmErnicReleaseURL+"/SHA256SUMS")
	if err != nil {
		return "", err
	}
	match := regexp.MustCompile(`([0-9a-f]{64})\s+(rocm-ernic_\S*\.g` + commit + `\.24\.04_amd64\.deb)`).FindSubmatch(checksums)
	if match == nil {
		return "", fmt.Errorf("the rocm-ernic nightly release no longer has the build of commit %s: the pinned commit has to be updated", commit)
	}
	tmp, err := os.MkdirTemp(cache, "rocm-ernic-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	deb := filepath.Join(tmp, "rocm-ernic.deb")
	if err := host.Download(ctx, versions.RocmErnicReleaseURL+"/"+string(match[2]), deb, string(match[1])); err != nil {
		return "", err
	}
	if _, err := host.Run(ctx, nil, "ar", "x", "--output", tmp, deb); err != nil {
		return "", err
	}
	data, err := filepath.Glob(filepath.Join(tmp, "data.tar.*"))
	if err != nil || len(data) != 1 {
		return "", fmt.Errorf("expected one data archive in the rocm-ernic package, got %d", len(data))
	}
	unpacked := filepath.Join(tmp, "unpacked")
	if err := os.Mkdir(unpacked, 0o755); err != nil {
		return "", err
	}
	if _, err := host.Run(ctx, nil, "tar", "-xf", data[0], "-C", unpacked, "--strip-components=2",
		"./usr/bin/rocm-ernic", "./usr/lib/x86_64-linux-gnu/rocm-ernic"); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", err
	}
	return binary, os.Rename(unpacked, dir)
}

// meshPort is the port the first rocm-ernic server of a cluster listens on
// for the others. The servers have their own network namespace: the port is
// free there.
const meshPort = 5000

// StartRDMAFabric starts the rocm-ernic server of each RDMA NIC of a
// cluster, and returns once they are started. It has to run in a new user
// and network namespace, which the servers stay in: there, without being
// root on the host, it gives each server a TAP device and joins them in a
// bridge, the Ethernet segment of the RDMA NICs.
//
// One server serves one NIC. The RDMA traffic does not go through the
// bridge: the servers form a mesh that carries it over TCP, on the loopback
// of the namespace. The first server is the manager of the mesh.
//
// The mesh delivers a message to the server that was told its destination
// RoCE address (GID). Each server is told the link-local address of its NIC:
// it derives from the MAC address, so it stays the same when the netdev
// moves into a Pod, and it needs no IP address. The kernel resolves it with
// neighbour discovery, which the bridge carries.
func StartRDMAFabric(ctx context.Context, name, binary string) error {
	state, err := Get(name)
	if err != nil {
		return err
	}
	dir, err := Dir(name)
	if err != nil {
		return err
	}
	setup := [][]string{
		{"link", "set", "lo", "up"},
		{"link", "add", "fabric", "type", "bridge"},
		{"link", "set", "fabric", "up"},
	}
	type server struct {
		dir    string
		device config.Device
		tap    string
	}
	var servers []server
	for _, node := range state.Cluster.Nodes {
		for _, device := range node.Devices(v1alpha1.DeviceTypeRDMANIC) {
			tap := fmt.Sprintf("tap%d", len(servers))
			setup = append(setup,
				[]string{"tuntap", "add", "dev", tap, "mode", "tap"},
				[]string{"link", "set", tap, "master", "fabric", "up"},
			)
			servers = append(servers, server{dir: filepath.Join(dir, node.Name), device: device, tap: tap})
		}
	}
	for _, args := range setup {
		if _, err := host.Run(ctx, nil, "ip", args...); err != nil {
			return err
		}
	}
	for i, server := range servers {
		backend := fmt.Sprintf("tcp:worker:127.0.0.1:%d", meshPort)
		if i == 0 {
			backend = fmt.Sprintf("tcp:manager:listen:%d", meshPort)
		}
		gid, err := config.LinkLocalAddress(server.device.MAC)
		if err != nil {
			return err
		}
		process := "rdma-" + server.device.Name
		if err := startProcess(server.dir, process, []string{"ERNIC_TCP_GUEST_GIDS=" + gid}, binary,
			"--socket", qemu.RDMASocket(server.dir, server.device.Name),
			"--backend", backend,
			"--tap", server.tap,
			"--mac", server.device.MAC,
			"--stats-file", filepath.Join(server.dir, process+".stats"),
			"--log-level", "info",
		); err != nil {
			return err
		}
		if err := waitSockets(ctx, qemu.RDMASocket(server.dir, server.device.Name)); err != nil {
			return fmt.Errorf("rocm-ernic did not start (see %s): %w", filepath.Join(server.dir, process+".log"), err)
		}
	}
	return nil
}

package qemu_test

import (
	"reflect"
	"testing"

	"github.com/lioneljouin/devicenetwork-lab/pkg/apis/v1alpha1"
	"github.com/lioneljouin/devicenetwork-lab/pkg/config"
	"github.com/lioneljouin/devicenetwork-lab/pkg/qemu"
)

func TestArgs(t *testing.T) {
	tests := []struct {
		name    string
		machine qemu.Machine
		want    []string
	}{
		{
			name: "machine with no device and no cluster NIC",
			machine: qemu.Machine{
				Node:    config.Node{Name: "builder", Index: 1, NUMANodes: []config.NUMANode{{CPUs: 4, MemoryMiB: 4096}}},
				Dir:     "/lab/builder",
				Disk:    "/lab/builder/disk.qcow2",
				SeedDir: "/lab/builder/seed",
				SSHPort: 2222,
			},
			want: []string{
				"-name", "builder",
				"-machine", "q35,accel=kvm",
				"-cpu", "host",
				"-smp", "4",
				"-m", "4096M",
				"-display", "none",
				"-daemonize",
				"-pidfile", "/lab/builder/qemu.pid",
				"-qmp", "unix:/lab/builder/qmp.sock,server=on,wait=off",
				"-serial", "file:/lab/builder/serial.log",
				"-device", "virtio-rng-pci,bus=pcie.0",
				"-drive", "file=/lab/builder/disk.qcow2,if=none,id=system,format=qcow2",
				"-device", "virtio-blk-pci,drive=system,bus=pcie.0",
				"-drive", "file.driver=vvfat,file.dir=/lab/builder/seed,file.label=cidata,format=raw,if=none,id=seed,readonly=on",
				"-device", "virtio-blk-pci,drive=seed,bus=pcie.0",
				"-object", "memory-backend-memfd,id=mem0,share=on,size=4096M",
				"-numa", "node,nodeid=0,cpus=0-3,memdev=mem0",
				"-netdev", "user,id=management,hostfwd=tcp:127.0.0.1:2222-:22",
				"-device", "virtio-net-pci,netdev=management,bus=pcie.0,mac=52:54:00:01:00:01",
			},
		},
		{
			name: "control plane with two NUMA nodes and every kind of device",
			machine: qemu.Machine{
				Node: config.Node{
					Name: "node2", Role: v1alpha1.RoleControlPlane, Index: 2,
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
				Dir:            "/lab/node2",
				Disk:           "/lab/node2/disk.qcow2",
				SeedDir:        "/lab/node2/seed",
				SSHPort:        2222,
				APIPort:        6443,
				ClusterSocket:  "/lab/cluster.sock",
				NetworkSockets: map[string]string{"data": "/lab/network-data.sock"},
			},
			want: []string{
				"-name", "node2",
				"-machine", "q35,accel=kvm",
				"-cpu", "host",
				"-smp", "6",
				"-m", "3072M",
				"-display", "none",
				"-daemonize",
				"-pidfile", "/lab/node2/qemu.pid",
				"-qmp", "unix:/lab/node2/qmp.sock,server=on,wait=off",
				"-serial", "file:/lab/node2/serial.log",
				"-device", "virtio-rng-pci,bus=pcie.0",
				"-drive", "file=/lab/node2/disk.qcow2,if=none,id=system,format=qcow2",
				"-device", "virtio-blk-pci,drive=system,bus=pcie.0",
				"-drive", "file.driver=vvfat,file.dir=/lab/node2/seed,file.label=cidata,format=raw,if=none,id=seed,readonly=on",
				"-device", "virtio-blk-pci,drive=seed,bus=pcie.0",
				"-object", "memory-backend-memfd,id=mem0,share=on,size=2048M",
				"-numa", "node,nodeid=0,cpus=0-3,memdev=mem0",
				"-object", "memory-backend-memfd,id=mem1,share=on,size=1024M",
				"-numa", "node,nodeid=1,cpus=4-5,memdev=mem1",
				"-netdev", "user,id=management,hostfwd=tcp:127.0.0.1:2222-:22,hostfwd=tcp:127.0.0.1:6443-:6443",
				"-device", "virtio-net-pci,netdev=management,bus=pcie.0,mac=52:54:00:02:00:01",
				"-netdev", "stream,id=cluster,server=off,addr.type=unix,addr.path=/lab/cluster.sock,reconnect-ms=1000",
				"-device", "virtio-net-pci,netdev=cluster,bus=pcie.0,mac=52:54:00:02:00:02",
				"-device", "pxb-pcie,id=root0,bus_nr=16,bus=pcie.0,numa_node=0",
				"-device", "pcie-root-port,id=root0port0,bus=root0,chassis=1",
				"-device", `{"bus":"root0port0","driver":"vfio-user-pci","id":"rdma0","socket":{"path":"/lab/node2/rdma-rdma0.sock","type":"unix"}}`,
				"-device", "pcie-root-port,id=root0port1,bus=root0,chassis=2",
				"-drive", "file=/lab/node2/nvme-nvme0.qcow2,if=none,id=drive-nvme0,format=qcow2",
				"-device", "nvme,id=nvme0,bus=root0port1,drive=drive-nvme0,serial=lab-2-2",
				"-device", "pxb-pcie,id=root1,bus_nr=32,bus=pcie.0,numa_node=1",
				"-device", "pcie-root-port,id=root1port0,bus=root1,chassis=17",
				"-netdev", "stream,id=net-sriov0,server=off,addr.type=unix,addr.path=/lab/network-data.sock,reconnect-ms=1000",
				"-device", "igb,id=sriov0,bus=root1port0,netdev=net-sriov0,mac=52:54:00:02:03:00",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := qemu.Args(tt.machine); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Args() =\n%q\nwant\n%q", got, tt.want)
			}
		})
	}
}

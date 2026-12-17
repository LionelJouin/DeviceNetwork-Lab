#!/usr/bin/env bash
# Sets up the emulated devices of a node at each boot, and fails if the node
# does not have the hardware of its profile. The functions are called at the
# end of this file, once for each NUMA node and device of the profile.
set -euo pipefail

RDMA_NETDEVS=()

fail() {
    echo "ERROR: $*" >&2
    exit 1
}

# netdev_of MAC prints the name of the netdev of a PCI device with this
# address, waiting for it to appear.
netdev_of() {
    local mac="$1" dev
    for _ in $(seq 1 100); do
        for dev in /sys/class/net/*; do
            if [[ -e "$dev/device" && "$(cat "$dev/address" 2>/dev/null)" == "$mac" ]]; then
                echo "${dev##*/}"
                return 0
            fi
        done
        sleep 0.1
    done
    fail "no netdev with the MAC address $mac"
}

# check_topology PCI_ADDRESS NUMA_NODE ROOT_BUS fails if the device is not on
# this NUMA node, below the PCIe root with this bus number.
check_topology() {
    local pci="$1" numa="$2" bus="$3" got
    got=$(cat "/sys/bus/pci/devices/$pci/numa_node")
    [[ "$got" == "$numa" ]] || fail "$pci: expected NUMA node $numa, got $got"
    got=$(readlink -f "/sys/bus/pci/devices/$pci")
    [[ "$got" == "/sys/devices/pci0000:$bus/"* ]] || fail "$pci: expected PCIe root $bus, got $got"
}

# numa_node NODE CPUS fails if the NUMA node does not have this many CPUs.
numa_node() {
    local node="$1" cpus="$2" got
    got=$(find "/sys/devices/system/node/node$node/" -maxdepth 1 -name 'cpu[0-9]*' | wc -l)
    [[ "$got" == "$cpus" ]] || fail "NUMA node $node: expected $cpus CPUs, got $got"
}

# rdma_exclusive fails if RDMA devices cannot be moved into Pods.
rdma_exclusive() {
    modprobe ib_core
    [[ "$(rdma system show)" == *"netns exclusive"* ]] || fail "the RDMA subsystem is not in exclusive network namespace mode"
}

# sriov_nic MAC NUMA_NODE ROOT_BUS [VF_MAC...] sets the NIC up and creates a
# virtual function for each VF_MAC.
sriov_nic() {
    local mac="$1" numa="$2" bus="$3"
    shift 3
    local pf pci vf_mac vf_pci i=0
    pf=$(netdev_of "$mac")
    pci=$(basename "$(readlink -f "/sys/class/net/$pf/device")")
    check_topology "$pci" "$numa" "$bus"
    ip link set "$pf" up
    (( $# )) || return 0
    # A VF takes the MAC address the PF gives it when its driver binds, and
    # may not change it afterwards: no driver binds before it is given.
    echo 0 > "/sys/bus/pci/devices/$pci/sriov_drivers_autoprobe"
    echo "$#" > "/sys/bus/pci/devices/$pci/sriov_numvfs"
    for vf_mac in "$@"; do
        ip link set "$pf" vf "$i" mac "$vf_mac"
        vf_pci=$(basename "$(readlink -f "/sys/bus/pci/devices/$pci/virtfn$i")")
        echo igbvf > "/sys/bus/pci/devices/$vf_pci/driver_override"
        echo "$vf_pci" > /sys/bus/pci/drivers_probe
        netdev_of "$vf_mac" > /dev/null
        check_topology "$vf_pci" "$numa" "$bus"
        i=$(( i + 1 ))
    done
}

# rdma_nic MAC NUMA_NODE ROOT_BUS sets the netdev of the RDMA NIC up.
rdma_nic() {
    local mac="$1" numa="$2" bus="$3" netdev pci
    netdev=$(netdev_of "$mac")
    pci=$(basename "$(readlink -f "/sys/class/net/$netdev/device")")
    check_topology "$pci" "$numa" "$bus"
    ip link set "$netdev" up
    RDMA_NETDEVS+=("$netdev")
}

# rdma_devices loads the RDMA driver, now that every netdev is up, and waits
# for the RDMA device of each of them.
rdma_devices() {
    local netdev
    (( ${#RDMA_NETDEVS[@]} )) || return 0
    modprobe ionic_rdma
    for netdev in "${RDMA_NETDEVS[@]}"; do
        for _ in $(seq 1 100); do
            [[ -n "$(ls "/sys/class/net/$netdev/device/infiniband" 2>/dev/null)" ]] && continue 2
            sleep 0.1
        done
        fail "$netdev: no RDMA device"
    done
}

# nvme_drive SERIAL NUMA_NODE ROOT_BUS SIZE_MIB fails if there is no such
# drive.
nvme_drive() {
    local serial="$1" numa="$2" bus="$3" size="$4" ctrl pci got
    for ctrl in /sys/class/nvme/nvme*; do
        [[ "$(xargs < "$ctrl/serial")" == "$serial" ]] || continue
        pci=$(basename "$(readlink -f "$ctrl/device")")
        check_topology "$pci" "$numa" "$bus"
        # The size is in sectors of 512 bytes.
        got=$(( $(cat "$ctrl/${ctrl##*/}n1/size") / 2048 ))
        [[ "$got" == "$size" ]] || fail "NVMe drive $serial: expected $size MiB, got $got"
        return 0
    done
    fail "no NVMe drive with the serial $serial"
}


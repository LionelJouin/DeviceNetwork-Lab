#!/usr/bin/env bash
# Provisions the node image, in a machine booted from the Fedora cloud image.
# K3S_VERSION is set by the caller.
set -euo pipefail

# The cloud image only has kernel-modules-core: the drivers of the emulated
# devices (igb, igbvf, ionic, ionic_rdma) are in kernel-modules. This may
# install a newer kernel, which the nodes boot.
dnf -y -q install kernel-modules kernel-modules-extra \
    rdma-core libibverbs-utils librdmacm-utils perftest \
    iproute pciutils ethtool numactl nvme-cli jq tar zstd

# k3s has no SELinux policy package for this Fedora release.
setenforce 0
sed -i 's/^SELINUX=.*/SELINUX=permissive/' /etc/selinux/config

# Both are set on the kernel command line, which also holds for the modules
# loaded from the initramfs:
# - Exclusive RDMA network namespace mode: an RDMA device can only be moved
#   into a Pod in this mode, and it can only be chosen while there is no other
#   network namespace.
# - ionic_rdma is not loaded when its device appears. It takes every interrupt
#   its netdev does not hold when it is loaded, and the netdev only holds its
#   own while it is up: loaded on a netdev that is down, it leaves none and
#   the netdev can never be set up. The node loads it once its netdevs are up.
grubby --update-kernel=ALL --args="ib_core.netns_mode=0 modprobe.blacklist=ionic_rdma"

# NetworkManager would run DHCP on the emulated NICs and on the interfaces
# of the Pods.
cat > /etc/NetworkManager/conf.d/lab.conf <<'CONF'
[keyfile]
unmanaged-devices=driver:igb;driver:igbvf;driver:ionic;interface-name:flannel*;interface-name:cni*;interface-name:veth*
CONF

# No swap: an empty configuration disables the default zram device.
touch /etc/systemd/zram-generator.conf

# k3s, not started: the node starts it as a server or as an agent. Its images
# are stored in the node image, so that a node does not download them.
curl -fsSL -o /usr/local/bin/k3s-install.sh https://get.k3s.io
INSTALL_K3S_VERSION="$K3S_VERSION" INSTALL_K3S_SKIP_ENABLE=true INSTALL_K3S_SKIP_START=true \
    INSTALL_K3S_SKIP_SELINUX_RPM=true sh /usr/local/bin/k3s-install.sh > /dev/null
mkdir -p /var/lib/rancher/k3s/agent/images
curl -fsSL -o /var/lib/rancher/k3s/agent/images/k3s-airgap-images-amd64.tar.zst \
    "https://github.com/k3s-io/k3s/releases/download/${K3S_VERSION/+/%2B}/k3s-airgap-images-amd64.tar.zst"

cat > /etc/systemd/system/lab-devices.service <<'UNIT'
[Unit]
Description=Set up the emulated devices of the lab
Before=k3s.service k3s-agent.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/local/sbin/lab-devices

[Install]
WantedBy=multi-user.target
UNIT

# Each node is a new machine for cloud-init and systemd.
dnf -q clean all
cloud-init clean --logs --machine-id --seed
sync

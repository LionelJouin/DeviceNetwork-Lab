package cluster

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/lioneljouin/devicenetwork-lab/pkg/config"
	"github.com/lioneljouin/devicenetwork-lab/pkg/host"
	"github.com/lioneljouin/devicenetwork-lab/pkg/qemu"
)

// writeSeed writes the cloud-init files of a machine: its name, the SSH key
// of root, and the addresses of its NICs.
func writeSeed(dir, instance, hostname, publicKey string, node config.Node, clusterNIC bool) error {
	network := fmt.Sprintf(`version: 2
ethernets:
  management:
    match:
      macaddress: "%s"
    set-name: management
    dhcp4: true
`, config.ManagementMAC(node.Index))
	if clusterNIC {
		network += fmt.Sprintf(`  cluster:
    match:
      macaddress: "%s"
    set-name: cluster
    addresses:
    - %s/24
`, config.ClusterMAC(node.Index), config.ClusterIP(node.Index))
	}
	files := map[string]string{
		"meta-data": fmt.Sprintf("instance-id: %s\nlocal-hostname: %s\n", instance, hostname),
		"user-data": fmt.Sprintf(`#cloud-config
disable_root: false
ssh_pwauth: false
users:
- name: root
  ssh_authorized_keys:
  - %s
`, strings.TrimSpace(publicKey)),
		"network-config": network,
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// generateKey creates an SSH key pair and returns its public key.
func generateKey(ctx context.Context, path string) (string, error) {
	if _, err := host.Run(ctx, nil, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", path); err != nil {
		return "", err
	}
	publicKey, err := os.ReadFile(path + ".pub")
	return string(publicKey), err
}

// startMachine starts the virtual machine of a node.
func startMachine(ctx context.Context, machine qemu.Machine) error {
	_, err := host.Run(ctx, nil, "qemu-system-x86_64", qemu.Args(machine)...)
	return err
}

// startProcess starts a process that outlives the lab command, and writes
// its PID and its output in the directory.
func startProcess(dir, name string, env []string, command string, args ...string) error {
	log, err := os.Create(filepath.Join(dir, name+".log"))
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(command, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	if err := cmd.Process.Release(); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name+".pid"), []byte(strconv.Itoa(pid)), 0o644)
}

// waitSockets waits for processes to create their Unix sockets.
func waitSockets(ctx context.Context, paths ...string) error {
	return poll(ctx, 10*time.Second, func() error {
		for _, path := range paths {
			if _, err := os.Stat(path); err != nil {
				return err
			}
		}
		return nil
	})
}

// stopProcesses stops the process of each PID file of a directory, at once.
func stopProcesses(dir string) error {
	pidFiles, err := filepath.Glob(filepath.Join(dir, "*.pid"))
	if err != nil {
		return err
	}
	var errs []error
	for _, pidFile := range pidFiles {
		pid, err := readPID(pidFile)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			errs = append(errs, fmt.Errorf("%s: %w", pidFile, err))
		}
	}
	return errors.Join(errs...)
}

// running tells if the process of a PID file exists.
func running(pidFile string) bool {
	pid, err := readPID(pidFile)
	return err == nil && syscall.Kill(pid, 0) == nil
}

func readPID(pidFile string) (int, error) {
	content, err := os.ReadFile(pidFile)
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(content)))
	if err != nil {
		return 0, fmt.Errorf("%s: %w", pidFile, err)
	}
	return pid, nil
}

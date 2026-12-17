package cluster

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/lioneljouin/devicenetwork-lab/pkg/config"
	"github.com/lioneljouin/devicenetwork-lab/pkg/host"
	"github.com/lioneljouin/devicenetwork-lab/pkg/qemu"
	"github.com/lioneljouin/devicenetwork-lab/pkg/versions"
)

//go:embed guest/image.sh
var imageScript string

// nodeImageSizeGiB is the size of the system drive of the nodes. The image
// only takes the space it uses.
const nodeImageSizeGiB = 30

// nodeImage returns the image the nodes boot from, building it if this
// version of it is not in the cache. It is a Fedora cloud image with the
// drivers of the emulated devices and k3s installed.
func nodeImage(ctx context.Context, out io.Writer) (string, error) {
	cache, err := host.CacheDir()
	if err != nil {
		return "", err
	}
	// The image depends on what it is built from: a change of any of them
	// gives another image.
	version := sha256.Sum256([]byte(versions.FedoraImage + versions.K3s + imageScript))
	image := filepath.Join(cache, "node-image", hex.EncodeToString(version[:6])+".qcow2")
	if _, err := os.Stat(image); err == nil {
		return image, nil
	}

	fedora := filepath.Join(cache, "downloads", versions.FedoraImage)
	if _, err := os.Stat(fedora); err != nil {
		fmt.Fprintf(out, "Downloading %s\n", versions.FedoraImage)
		checksums, err := host.Fetch(ctx, versions.FedoraImagesURL+"/"+versions.FedoraChecksums)
		if err != nil {
			return "", err
		}
		match := regexp.MustCompile(`SHA256 \(` + regexp.QuoteMeta(versions.FedoraImage) + `\) = ([0-9a-f]{64})`).FindSubmatch(checksums)
		if match == nil {
			return "", fmt.Errorf("no checksum of %s in %s", versions.FedoraImage, versions.FedoraChecksums)
		}
		if err := host.Download(ctx, versions.FedoraImagesURL+"/"+versions.FedoraImage, fedora, string(match[1])); err != nil {
			return "", err
		}
	}

	fmt.Fprintln(out, "Building the node image (once, a few minutes)")
	dir, err := os.MkdirTemp(filepath.Dir(fedora), "node-image-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	// A machine left running by a failed build is stopped with its directory.
	defer func() { _ = stopProcesses(dir) }()

	disk := filepath.Join(dir, "disk.qcow2")
	if _, err := host.Run(ctx, nil, "cp", fedora, disk); err != nil {
		return "", err
	}
	if _, err := host.Run(ctx, nil, "qemu-img", "resize", "-q", disk, fmt.Sprintf("%dG", nodeImageSizeGiB)); err != nil {
		return "", err
	}
	key := filepath.Join(dir, "id_ed25519")
	publicKey, err := generateKey(ctx, key)
	if err != nil {
		return "", err
	}
	builder := config.Node{Name: "builder", Index: 1, NUMANodes: []config.NUMANode{{CPUs: 4, MemoryMiB: 4096}}}
	seed := filepath.Join(dir, "seed")
	if err := writeSeed(seed, "builder", "builder", publicKey, builder, false); err != nil {
		return "", err
	}
	port, err := host.FreePort()
	if err != nil {
		return "", err
	}
	if err := startMachine(ctx, qemu.Machine{Node: builder, Dir: dir, Disk: disk, SeedDir: seed, SSHPort: port}); err != nil {
		return "", err
	}
	target := sshTarget{key: key, port: port}
	if err := target.wait(ctx); err != nil {
		return "", fmt.Errorf("the machine building the node image did not start: %w", err)
	}
	if _, err := target.script(ctx, imageScript, "K3S_VERSION='"+versions.K3s+"'"); err != nil {
		return "", fmt.Errorf("failed to provision the node image: %w", err)
	}
	// The connection closes before the command returns.
	_, _ = target.run(ctx, nil, "poweroff")
	if err := poll(ctx, 2*time.Minute, func() error {
		if running(qemu.PIDFile(dir)) {
			return fmt.Errorf("the machine building the node image is still running")
		}
		return nil
	}); err != nil {
		return "", err
	}

	if err := os.MkdirAll(filepath.Dir(image), 0o755); err != nil {
		return "", err
	}
	return image, os.Rename(disk, image)
}

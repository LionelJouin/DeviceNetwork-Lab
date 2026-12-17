package cluster

import (
	"context"
	"fmt"
	"os/exec"

	"github.com/lioneljouin/devicenetwork-lab/pkg/config"
)

// LoadImages copies container images of the Docker daemon of the host into
// every node of a cluster.
func LoadImages(ctx context.Context, name string, images []string) error {
	state, err := Get(name)
	if err != nil {
		return err
	}
	return state.onEachNode(state.Cluster.Nodes, func(_ config.Node, target sshTarget) error {
		save := exec.CommandContext(ctx, "docker", append([]string{"save"}, images...)...)
		archive, err := save.StdoutPipe()
		if err != nil {
			return err
		}
		if err := save.Start(); err != nil {
			return err
		}
		_, err = target.run(ctx, archive, "k3s ctr images import -")
		if waitErr := save.Wait(); err == nil && waitErr != nil {
			err = fmt.Errorf("docker save: %w", waitErr)
		}
		return err
	})
}

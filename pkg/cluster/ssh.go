package cluster

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/lioneljouin/devicenetwork-lab/pkg/host"
)

// sshTarget is the SSH server of a machine, reached through a port of the
// host.
type sshTarget struct {
	key  string
	port int
}

func (t sshTarget) args(command ...string) []string {
	args := []string{
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "LogLevel=ERROR",
		"-o", "ConnectTimeout=5",
		"-i", t.key,
		"-p", fmt.Sprint(t.port),
		"root@127.0.0.1",
	}
	return append(args, command...)
}

// run runs a command in the machine and returns its standard output.
func (t sshTarget) run(ctx context.Context, stdin io.Reader, command string) (string, error) {
	return host.Run(ctx, stdin, "ssh", t.args(command)...)
}

// script runs a bash script in the machine, with this environment.
func (t sshTarget) script(ctx context.Context, script string, env ...string) (string, error) {
	return t.run(ctx, strings.NewReader(script), strings.Join(append(env, "bash -s"), " "))
}

// interactive runs a command in the machine, or a shell without one, on the
// terminal of the caller.
func (t sshTarget) interactive(ctx context.Context, command []string) error {
	cmd := exec.CommandContext(ctx, "ssh", t.args(command...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// wait waits for the SSH server of the machine, and for cloud-init to finish.
func (t sshTarget) wait(ctx context.Context) error {
	return poll(ctx, 5*time.Minute, func() error {
		// cloud-init exits with 2 when it is done with warnings: it always
		// has one, setting the hostname before the system bus is there.
		_, err := t.run(ctx, nil, "cloud-init status --wait > /dev/null || [ $? -eq 2 ]")
		return err
	})
}

// poll calls check every second until it succeeds, and fails with its last
// error once the timeout is reached.
func poll(ctx context.Context, timeout time.Duration, check func() error) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		err := check()
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out after %s: %w", timeout, err)
		case <-time.After(time.Second):
		}
	}
}

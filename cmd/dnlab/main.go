// dnlab creates Kubernetes clusters made of virtual machines with emulated
// hardware: NUMA nodes, PCIe roots, SR-IOV NICs, RDMA NICs and NVMe drives.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/lioneljouin/devicenetwork-lab/pkg/cluster"
	"github.com/lioneljouin/devicenetwork-lab/pkg/config"
	"github.com/lioneljouin/devicenetwork-lab/pkg/netswitch"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := root().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(1)
	}
}

func root() *cobra.Command {
	root := &cobra.Command{
		Use:           "dnlab",
		Short:         "Kubernetes clusters of virtual machines with emulated hardware",
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	var configPath string
	create := &cobra.Command{
		Use:   "create",
		Short: "Create a cluster from a Cluster file",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved, err := config.Load(configPath)
			if err != nil {
				return err
			}
			return cluster.Create(cmd.Context(), resolved, os.Stdout)
		},
	}
	create.Flags().StringVar(&configPath, "config", "", "path of the Cluster file")
	_ = create.MarkFlagRequired("config")

	root.AddCommand(
		create,
		&cobra.Command{
			Use:   "delete CLUSTER",
			Short: "Delete a cluster",
			Args:  cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				return cluster.Delete(args[0])
			},
		},
		&cobra.Command{
			Use:   "list",
			Short: "List the clusters and their nodes",
			Args:  cobra.NoArgs,
			RunE: func(_ *cobra.Command, _ []string) error {
				return list()
			},
		},
		&cobra.Command{
			Use:   "kubeconfig CLUSTER",
			Short: "Print the path of the kubeconfig file of a cluster",
			Args:  cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				if _, err := cluster.Get(args[0]); err != nil {
					return err
				}
				path, err := cluster.Kubeconfig(args[0])
				fmt.Println(path)
				return err
			},
		},
		&cobra.Command{
			Use:   "ssh CLUSTER NODE [COMMAND...]",
			Short: "Run a command in a node, or a shell without one",
			Args:  cobra.MinimumNArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				return cluster.SSH(cmd.Context(), args[0], args[1], args[2:])
			},
		},
		&cobra.Command{
			Use:   "load CLUSTER IMAGE...",
			Short: "Copy container images of the Docker daemon into every node",
			Args:  cobra.MinimumNArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				return cluster.LoadImages(cmd.Context(), args[0], args[1:])
			},
		},
		&cobra.Command{
			// Run by create in a new user and network namespace.
			Use:    "rdma-fabric CLUSTER ROCM_ERNIC",
			Hidden: true,
			Args:   cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				return cluster.StartRDMAFabric(cmd.Context(), args[0], args[1])
			},
		},
		&cobra.Command{
			// Started by create: it serves the networks of a cluster for as
			// long as the cluster exists.
			Use:    "switch SOCKET...",
			Hidden: true,
			Args:   cobra.MinimumNArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				errs := make(chan error)
				for _, socket := range args {
					go func() { errs <- netswitch.New().Listen(socket) }()
				}
				return <-errs
			},
		},
	)
	return root
}

func list() error {
	names, err := cluster.List()
	if err != nil {
		return err
	}
	fmt.Printf("%-16s %-16s %-14s %-16s %5s %8s  %s\n", "CLUSTER", "NODE", "ROLE", "PROFILE", "CPUS", "MEMORY", "STATUS")
	for _, name := range names {
		state, err := cluster.Get(name)
		if err != nil {
			return err
		}
		for _, node := range state.Cluster.Nodes {
			fmt.Printf("%-16s %-16s %-14s %-16s %5d %6dMi  %s\n", name, node.Name, node.Role, node.Profile,
				node.CPUs(), node.MemoryMiB(), cluster.NodeStatus(name, node.Name))
		}
	}
	return nil
}

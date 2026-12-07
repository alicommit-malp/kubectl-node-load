package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/kubernetes"
	_ "k8s.io/client-go/plugin/pkg/client/auth"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const (
	clearScreenSeq = "\x1b[H\x1b[2J"
)

type options struct {
	config    *genericclioptions.ConfigFlags
	watch     bool
	interval  time.Duration
	threshold int
	ascii     bool
	selector  string
	bar       string
	sortBy    string
}

func main() {
	o := options{config: genericclioptions.NewConfigFlags(true)}
	cmd := &cobra.Command{
		Use:   "kubectl node-load",
		Short: "Show at a glance which nodes are under pressure",
		Long: `Draws one row per node: how many pods it runs, a CPU bar and a memory bar.
The node with the most pods comes first, so uneven spread is easy to see.
The CPU and memory bars are real usage against what the node can hold. A node
only gets a warning when something is wrong.

Real usage comes from metrics-server when the cluster has one, otherwise from
the kubelets through the API server. Nothing is installed on the cluster.`,
		Example: `  kubectl node-load
  kubectl node-load --watch
  kubectl node-load --sort cpu
  kubectl node-load -l node-role.kubernetes.io/worker
  kubectl node-load --threshold 70 --context staging`,
		Version:       version,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return o.run(ctx)
		},
	}
	cmd.SetVersionTemplate("kubectl node-load {{.Version}}\n")
	flags := cmd.Flags()
	flags.BoolVarP(&o.watch, "watch", "w", false, "Keep running and redraw the screen")
	flags.DurationVar(&o.interval, "interval", 5*time.Second, "Time between redraws with --watch")
	flags.IntVar(&o.threshold, "threshold", 80, "Usage percent from which a node counts as under pressure")
	flags.BoolVar(&o.ascii, "ascii", false, "Draw with plain ASCII characters")
	flags.StringVar(&o.bar, "bar", "thin", "Thickness of the bars: "+strings.Join(barKinds, ", "))
	flags.StringVarP(&o.selector, "selector", "l", "", "Only show nodes matching this label selector, e.g. -l pool=batch")
	flags.StringVar(&o.sortBy, "sort", "pods", "Order of the rows, highest first: "+strings.Join(sortKeys, ", "))
	flags.BoolP("help", "h", false, "Show help for kubectl node-load")
	flags.Bool("version", false, "Show the version of kubectl node-load")
	// Pods of all namespaces are always counted, so there is no namespace flag.
	o.config.Namespace = nil
	o.config.AddFlags(flags)

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func (o options) run(ctx context.Context) error {
	if o.threshold < 1 || o.threshold > 100 {
		return fmt.Errorf("--threshold must be between 1 and 100, got %d", o.threshold)
	}
	if !slices.Contains(barKinds, o.bar) {
		return fmt.Errorf("--bar must be one of %s, got %q", strings.Join(barKinds, ", "), o.bar)
	}
	if !slices.Contains(sortKeys, o.sortBy) {
		return fmt.Errorf("--sort must be one of %s, got %q", strings.Join(sortKeys, ", "), o.sortBy)
	}
	if o.watch && o.interval < time.Second {
		return fmt.Errorf("--interval must be at least 1s, got %s", o.interval)
	}

	restConfig, err := o.config.ToRESTConfig()
	if err != nil {
		return fmt.Errorf("load kubeconfig: %w", err)
	}
	// One kubelet request per node has to fit into a redraw on large clusters.
	restConfig.QPS, restConfig.Burst = 50, 100
	clientset, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return fmt.Errorf("create client: %w", err)
	}
	get := func(ctx context.Context, path string) ([]byte, error) {
		return clientset.Discovery().RESTClient().Get().AbsPath(path).DoRaw(ctx)
	}

	fd := int(os.Stdout.Fd())
	// escapes is true when stdout is a terminal that understands ANSI codes.
	escapes := term.IsTerminal(fd) && os.Getenv("TERM") != "dumb" && enableEscapes(fd)

	draw := func() error {
		snap, err := collect(ctx, clientset, get, o.selector)
		if err != nil {
			return err
		}
		if err := sortNodes(snap.Nodes, o.sortBy); err != nil {
			return err
		}
		var out bytes.Buffer
		if o.watch && escapes {
			out.WriteString(clearScreenSeq)
		}
		render(&out, snap, o.style(fd, escapes))
		if o.watch && !escapes {
			out.WriteString("\n")
		}
		_, err = os.Stdout.Write(out.Bytes())
		return err
	}

	err = draw()
	if ctx.Err() != nil {
		return nil
	}
	if err != nil || !o.watch {
		return err
	}
	ticker := time.NewTicker(o.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			err := draw()
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				// The last good frame stays on screen; the next tick tries again.
				fmt.Fprintf(os.Stderr, "error: %v (trying again in %s)\n", err, o.interval)
			}
		}
	}
}

func (o options) style(fd int, escapes bool) style {
	s := style{ascii: o.ascii, bar: o.bar, threshold: o.threshold}
	if !term.IsTerminal(fd) {
		return s
	}
	if width, _, err := term.GetSize(fd); err == nil {
		s.termWidth = width
	}
	s.color = escapes && os.Getenv("NO_COLOR") == ""
	return s
}

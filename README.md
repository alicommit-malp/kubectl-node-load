# kubectl node-load

See at a glance which nodes of a Kubernetes cluster are under pressure.

```
NODE    PODS                             CPU                   MEMORY
node-1  ━━━━━━━━━━━━━━━━━━━━  38   61%   ━━━━━━━━━━━━━─  91%   ━━━━━━━━──────  58%   ⚠ cpu high, MemoryPressure
node-2  ━━━━━━━━              15   24%   ━━━━──────────  31%   ━━━━━━────────  44%
node-3  ━━━━━                  9   15%   ━━━───────────  22%   ━━━━━─────────  35%

62 pods on 3 nodes · 1 node under pressure
```

One row per node, the node with the most pods first:

- **PODS**: a bar that compares the nodes with each other (the fullest node
  gets the full bar), the number of running pods, and the node's share of all
  running pods in the cluster. Uneven spread shows as a staircase.
- **CPU / MEMORY**: real usage against what the node can hold.
- A warning appears only when something is wrong.
- `n/a` instead of a percent means there is no usage reading for that node.

## Install

```
kubectl krew install node-load
kubectl node-load
```

For a shorter command, link it under a second name:

```
ln -s ~/.krew/bin/kubectl-node_load ~/.krew/bin/kubectl-load
kubectl load
```

## Warnings

| Warning | Meaning |
|---|---|
| `cpu high`, `memory high` | Real usage is at or above `--threshold` (default 80%). |
| `cpu booked`, `memory booked` | Pod requests reserve 95% or more of the node. New pods will not fit. |
| `pod limit` | The node holds 95% or more of the pods it is allowed to run. |
| `MemoryPressure`, `DiskPressure`, `PIDPressure` | The kubelet reports this condition. |
| `NotReady` | The node is not ready. |

A cordoned node is marked `cordoned`. That alone does not count as pressure.

## Where the numbers come from

Nothing is installed on the cluster. The plugin only reads.

1. Real usage is read from metrics-server when the cluster has one.
2. Otherwise each kubelet is asked through the API server
   (`nodes/proxy`, the kubelet summary).
3. If neither can be read, the bars show pod requests instead, and the output
   says so.

Required permissions: `list` on `nodes` and on `pods` in all namespaces. For
real usage, either `list` on `nodes.metrics.k8s.io` or `get` on `nodes/proxy`.

## Flags

| Flag | Default | Meaning |
|---|---|---|
| `-w`, `--watch` | off | Keep running and redraw the screen. |
| `--interval` | `5s` | Time between redraws with `--watch`. |
| `--threshold` | `80` | Usage percent from which a node counts as under pressure. |
| `--ascii` | off | Draw with plain ASCII characters. |
| `--bar` | `thin` | Thickness of the bars: `thin`, `medium` or `thick`. `--ascii` overrides it. |
| `-l`, `--selector` | all nodes | Only show nodes matching a label selector, e.g. `-l pool=batch`. |
| `--sort` | `pods` | Order of the rows, highest first: `pods`, `cpu`, `memory` or `name`. |

The usual kubectl flags such as `--context` and `--kubeconfig` work too.
Colors are switched off when the output is not a terminal or `NO_COLOR` is set.

## Build

```
go build -o kubectl-node_load .
```

## License

Apache-2.0

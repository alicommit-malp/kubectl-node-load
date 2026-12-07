# kubectl node-load

See at a glance how evenly the pods of a Kubernetes cluster are spread over
its nodes for the hardware each node has, and which nodes are under pressure.

```
NODE       ROLE  BALANCE                          PODS       SIZE      CPU                   MEMORY                DISK
                  fair share ▾
worker-3   w     ━━━━━━━━━━━━┃━━━       +5 pods   22   22%    8c 16G   ━━────────────  15%   ━━━───────────  23%   ━━━━──────────  25%
control-1  cp+w  ━━━━━━━━━━━━┃━          +1 pod   18   18%    8c 16G   ━━────────────  13%   ━━━───────────  24%   ━─────────────   9%
worker-1   w     ━━━━━━━━━━━━┃          +0 pods   32   32%   16c 28G   ━─────────────   4%   ━━━━━─────────  35%   ━━━━━━━───────  53%
worker-2   w     ━━━━━━━━━━  ┃          -5 pods   27   27%   16c 28G   ━─────────────   4%   ━━━━━─────────  34%   ━━━━━─────────  34%

99 pods on 4 nodes · uneven: worker-3 has 5 pods more than its share · no node under pressure
hidden: 3 cp nodes, 40 DaemonSet pods (--all shows them, see --help)
```

One row per node, the node with the most pods too many first:

- **ROLE**: `w` for a worker, `cp` for a dedicated control-plane node, or
  `cp+w` for a control-plane node that also takes normal pods.
- **BALANCE**: the pods the node runs against its fair share. The bar reaches
  the `fair share` line when the node runs exactly its fair number of pods. A
  bar that crosses the line is a node with too many pods for its size; the
  number says how many. A bar that stops short has room.
- **PODS**: running pods on the node and its share of all running pods.
- **SIZE**: the machine, as CPU cores and memory.
- **CPU / MEMORY / DISK**: real usage against what the node can hold. DISK is
  the node's root filesystem.
- A warning appears only when something is wrong.
- `n/a` instead of a percent means there is no usage reading for that node.

## How BALANCE is calculated

A node's fair number of pods is its share of the hardware times the number of
running pods:

```
hardware share = average of (node cores / all cores) and (node memory / all memory)
fair pods      = hardware share x all running pods
difference     = running pods - fair pods
```

Example, on a cluster with 60 cores, 112 GB of memory and 172 running pods, for
a node with 8 cores and 16 GB that runs 32 pods:

1. Its share of the cores is 8 / 60 = 13.3%, of the memory 16 / 112 = 14.3%.
   The average, its hardware share, is 13.8%.
2. Its fair number of pods is 13.8% of 172 = 24.
3. It runs 32, so it has **+8 pods**: 8 more than its share.
4. The bar is 32 / 24 = 135% of the way to the `fair share` line, so a third
   of it crosses the line.

A node that runs exactly its fair number is marked `even`. The last line of
the output calls the cluster `uneven` when the node with the most pods too
many runs at least 20% and at least 2 pods more than its fair number, and
`pods balanced` otherwise.

What the calculation assumes:

- Every pod counts the same, whatever it needs. How heavy the pods really are
  shows in the CPU and MEMORY bars.
- Cores and memory weigh the same in the hardware share. Clock speed, disk
  speed and the like are not known to Kubernetes and are not part of it.
- Every node shown is expected to take its share. A node that is cordoned or
  not ready takes none: its hardware and its pods are left out of the
  calculation and its balance bar stays empty.

## What is left out by default

Two things would distort the balance, so they are left out unless you ask for
them:

- **Dedicated control-plane nodes.** A control-plane node is dedicated when
  it has the label `node-role.kubernetes.io/control-plane` and a taint with
  that key and the effect `NoSchedule` or `NoExecute`, which keeps normal pods
  off it. Such a node would look underused and make the other nodes look
  fuller. A control-plane node without that taint also works as a worker and
  is shown like any other node. If every node is a dedicated control-plane
  node, they are shown.
- **DaemonSet pods.** A DaemonSet puts the same pod on every node whatever
  its size, which makes small nodes look fuller. They are not counted as pods
  of a node, but they still count towards its requests and its pod limit.

Every run says in one line what was left out:

```
hidden: 3 cp nodes, 40 DaemonSet pods (--all shows them, see --help)
```

`--all` brings both back. `--include-control-plane` and `--include-daemonsets`
bring them back one at a time.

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
| `cpu high`, `memory high`, `disk high` | Real usage is at or above `--threshold` (default 80%). |
| `cpu 97% booked`, `memory 97% booked` | Pod requests reserve 95% or more of the node. New pods will not fit. |
| `pod limit` | The node holds 95% or more of the pods it is allowed to run. |
| `MemoryPressure`, `DiskPressure`, `PIDPressure` | The kubelet reports this condition. |
| `NetworkUnavailable` | The network of the node is not set up. |
| `NotReady` | The node is not ready. |

A cordoned node says `cordoned` where its balance would be. That alone does
not count as pressure.

## Where the numbers come from

Nothing is installed on the cluster. The plugin only reads.

1. CPU and memory usage are read from metrics-server when the cluster has one.
2. Otherwise each kubelet is asked through the API server
   (`nodes/proxy`, the kubelet summary).
3. If neither can be read, the bars show pod requests instead, and the output
   says so.

Disk usage is only known to the kubelets, so it is always read from them. When
they cannot be read, the DISK column is left out and a note says why.

Required permissions: `list` on `nodes` and on `pods` in all namespaces. For
CPU and memory usage, either `list` on `nodes.metrics.k8s.io` or `get` on
`nodes/proxy`. For disk usage, `get` on `nodes/proxy`.

## Narrow terminals and long names

The table never gets wider than the terminal. When a row does not fit, it
gives things up in this order:

1. The bars get shorter.
2. A domain that every node name ends in, such as
   `.eu-central-1.compute.internal`, is cut off.
3. Warnings are cut down, at most to their mark.
4. Long node names lose their middle (`gke-produc…3c4d-0001`), down to 20
   characters.
5. The SIZE, ROLE, PODS and DISK columns are dropped, in that order.
6. The bars get shorter once more and names go down to 8 characters.

The balance, CPU and memory bars always stay, and so does the mark of a
warning. A note under the table says when names were shortened. Output that
is not a terminal (a pipe or a file) is never shortened.

With `--watch` the frame also fits the height of the terminal: rows that do
not fit are counted in a line under the table, and the summary still covers
all nodes. The last line shows when the frame was drawn.

If the bars look ragged, the terminal font draws line characters at double
width (common with East Asian fonts). Use `--ascii`.

## Flags

| Flag | Default | Meaning |
|---|---|---|
| `-w`, `--watch` | off | Keep running and redraw the screen. |
| `--interval` | `5s` | Time between redraws with `--watch`. |
| `--threshold` | `80` | Usage percent from which a node counts as under pressure. |
| `--ascii` | off | Draw with plain ASCII characters. |
| `--bar` | `thin` | Thickness of the bars: `thin`, `medium` or `thick`. `--ascii` overrides it. |
| `--include-control-plane` | off | Also show dedicated control-plane nodes. |
| `--include-daemonsets` | off | Also count DaemonSet pods as pods of a node. |
| `--all` | off | Both of the above. |
| `-l`, `--selector` | all nodes | Only show nodes matching a label selector, e.g. `-l pool=batch`. |
| `--sort` | `balance` | Order of the rows, highest first: `balance`, `pods`, `cpu`, `memory`, `disk` or `name`. |

The usual kubectl flags such as `--context` and `--kubeconfig` work too.
Colors are switched off when the output is not a terminal or `NO_COLOR` is set.

## Build

```
go build -o kubectl-node_load .
```

## License

Apache-2.0

# Setup and Installation

## Build from Source

```shell
$ git clone http://github.com/cloud-bulldozer/k8s-netperf
$ cd k8s-netperf
$ make build
```

## Build Container Image

```shell
$ git clone http://github.com/cloud-bulldozer/k8s-netperf
$ cd k8s-netperf
$ make container-build
```

## Testing locally with kind

```shell
$ kind create cluster --config testing/kind-config.yaml
$ kubectl label node kind-worker  node-role.kubernetes.io/worker=""
$ kubectl label node kind-worker2 node-role.kubernetes.io/worker=""
$ k8s-netperf --config netperf.yml
```

## Label nodes
k8s-netperf will make the best decision it can to schedule the client and server in your cluster. However,
you can provide hints to ensure the client and server lands on specific nodes.

To do this, apply a label to the nodes you want the client and server running

```shell
$ oc label nodes node-name netperf=client
$ oc label nodes node-name netperf=server
```

## Running with Pods
Ensure your `kubeconfig` is properly set to the cluster you would like to run `k8s-netperf` against.

also be sure to create a `netperf` namespace. (Not over-writable yet)

```shell
$ kubectl create ns netperf
$ kubectl create sa -n netperf netperf
```

If you run with `--all`, you will need to allow `hostNetwork` for the netperf sa.

Example
```shell
$ oc adm policy add-scc-to-user hostnetwork -z netperf
```

Additional setup:
```shell
$ kubectl create ns netperf
$ kubectl create sa netperf -n netperf
```

Additional setup for the `--ib-write-bw` flag:
```shell
$ oc adm policy add-scc-to-user privileged -z netperf
$ oc adm policy add-scc-to-group privileged system:serviceaccounts:netperf
```


## Basic Usage

```shell
$ ./bin/amd64/k8s-netperf --help
A tool to run network performance tests in Kubernetes cluster

Usage:
  k8s-netperf [flags]

Flags:
      --config string             K8s netperf Configuration File (default "netperf.yml")
      --netperf                   Use netperf as load driver (default true)
      --iperf                     Use iperf3 as load driver
      --uperf                     Use uperf as load driver
      --ib-write-bw string        Use ib_write_bw as load driver, requires nic:gid format (e.g., mlx5_0:0, requires --privileged and --hostNet)
      --clean                     Clean-up resources created by k8s-netperf (default true)
      --json                      Instead of human-readable output, return JSON to stdout
      --local                     Run network performance tests with Server-Pods/Client-Pods on the same Node
      --vm                        Launch Virtual Machines instead of pods for client/servers
      --image string              Benchmark pod image; pin it by digest (repo@sha256:...) to run one known image, pulled only if the node lacks it (default "quay.io/cloud-bulldozer/k8s-netperf:latest")
      --vm-image string           Use specified VM image (default "quay.io/containerdisks/fedora:39")
      --sockets uint32            Number of Sockets for VM (default 2)
      --cores uint32              Number of cores for VM (default 2)
      --threads uint32            Number of threads for VM (default 1)
      --cpu string                CPU request and limit for every benchmark pod container, e.g. 2 or 500m (requires --memory); requests equal to limits give the pods the Guaranteed QoS class
      --memory string             Memory request and limit for every benchmark pod container, e.g. 2Gi (requires --cpu)
      --ready-timeout duration    How long to wait for each benchmark Deployment to have a ready pod before failing with the pods' waiting reasons (default 10m0s)
      --across                    Place the client and server across availability zones
      --all                       Run all tests scenarios - hostNet and podNetwork (if possible)
      --hostNet                   Run only hostNetwork tests (no podNetwork tests)
      --debug                     Enable debug log
      --udnl2                     Create and use a layer2 UDN as a primary network.
      --udnl3                     Create and use a layer3 UDN as a primary network.
      --udnPluginBinding string   UDN with VMs only - the binding method of the UDN interface, select 'passt' or 'l2bridge' (default "passt")
      --bridge string             Name of the NetworkAttachmentDefinition to be used for bridge interface
      --bridgeNamespace string    Namespace of the NetworkAttachmentDefinition for bridge interface (default "default")
      --bridgeNetwork string      Json file for the VM network defined by the bridge interface - bridge should be enabled (default "bridgeNetwork.json")
      --prom string               Prometheus URL
      --uuid string               User provided UUID
      --search string             OpenSearch URL, if you have auth, pass in the format of https://user:pass@url:port
      --index string              OpenSearch Index to save the results to, defaults to k8s-netperf
      --metrics                   Show all system metrics retrieved from prom
      --tcp-tolerance float       Allowed %diff from hostNetwork to podNetwork, anything above tolerance will result in k8s-netperf exiting 1. (default 10)
      --version                   k8s-netperf version
      --csv                       Archive results, cluster and benchmark metrics in CSV files (default true)
      --serverIP string           External Server IP Address
      --server-kubeconfig string  Kubeconfig of a second cluster to run the server side on (cross-cluster mode); the client stays on the default kubeconfig's cluster
      --server-domain string      DNS suffix the client cluster uses for the server cluster's Services; service: true entries target <svc>.netperf.svc.<domain> (requires --server-kubeconfig)
      --server-prom string        Prometheus URL for the server cluster in cross-cluster mode (discovered on OpenShift)
      --privileged                Run pods with privileged security context
      --annotation stringArray    Add KEY=VALUE annotation to benchmark pods and VMIs (repeatable)
      --label stringArray         Add KEY=VALUE label to benchmark pods and VMIs (repeatable)
  -h, --help                      help for k8s-netperf
```

## Flag Details

- `--across` places the server in another availability zone than the client, using the `topology.kubernetes.io/zone` node label. The run fails if the cluster has fewer than two zones, or if the pods end up in the same zone, for example because nodes labeled `netperf=client`/`netperf=server` share a zone. It cannot be combined with `--serverIP`.
- `--cpu` and `--memory` set the same value as request and limit on every benchmark pod container, which gives the pods the Guaranteed QoS class. Both are required together. See [Guaranteed QoS pods](advanced-usage.md#guaranteed-qos-pods).
- `--ready-timeout` (default `10m`) bounds the wait for each benchmark Deployment to have a ready pod. When it passes, or at once if the Deployment cannot create pods, the run fails and lists why the pods are not ready, for example `ErrImagePull` or `Unschedulable`. Raise it when image pulls are slow.
- `--json` will reduce all output to just the JSON result, allowing users to feed the result to `jq` or other tools. It also writes the same complete payload, including TCP retransmissions and UDP loss, to `result-<timestamp>.json`. Only output to the screen will be the result JSON or errors.
- `--clean=true` will delete all the resources the project creates (deployments and services)
- `--uuid` sets the run UUID written to the results; without it a random one is generated. The `netperf` namespace a run creates (in cross-cluster mode, on both clusters) carries it in the annotation `k8s-netperf.cloud-bulldozer.io/run-uuid`, so a caller can recognize its own namespace, for example to clean up after `--clean=false`. In same-cluster mode an existing namespace (reused with `--clean=false`) is not annotated or changed; cross-cluster mode refuses one. The mark identifies a run only if each run uses its own UUID.
- `--serverIP` accepts a string (IP Address). Example  44.243.95.221. k8s-netperf assumes this as server address and the client sends requests to this IP address.
- `--image` sets the image of every benchmark pod. A digest-pinned image (`repo@sha256:...`) is pulled only if the node lacks it (`imagePullPolicy: IfNotPresent`); other references keep `imagePullPolicy: Always`. See [Pinning the benchmark image](advanced-usage.md#pinning-the-benchmark-image).
- `--server-kubeconfig`, `--server-domain` and `--server-prom` run the client on the default kubeconfig's cluster and the server on another cluster. See [Cross-Cluster Mode](cross-cluster.md).
- `--prom` accepts a string (URL). Example  http://localhost:9090
  - When using `--prom` with a non-openshift cluster, it will be necessary to pass the prometheus URL.
- `--metrics` will enable displaying prometheus captured metrics to stdout. By default they will be written to a csv file.
- `--iperf` will enable the iperf3 load driver for any stream test (TCP_STREAM, UDP_STREAM). iperf3 doesn't have a RR or CRR test-type.
- `--uperf` will enable the uperf load driver for any stream test (TCP_STREAM, UDP_STREAM). uperf doesn't have CRR test-type.
- `--ib-write-bw $NIC:$GID` will enable the ib-write-bw load driver for any stream UDP_STREAM tests. ib_write_bw doesn't have CRR test-type.
- `--annotation KEY=VALUE` adds an annotation to every benchmark pod template and VMI. Repeat the option to stack multiple annotations; values may contain `=`. Empty, malformed, duplicate, and k8s-netperf-managed keys (Istio and network configuration annotations) are rejected before workloads are created.
- `--label KEY=VALUE` adds a label to every benchmark pod template and VMI. Repeat the option to stack multiple labels. Keys and values must be valid Kubernetes labels; empty, malformed, or duplicate labels are rejected. The `app` and `role` labels are managed by k8s-netperf for workload and service selection and cannot be supplied.

> *Note: With OpenShift, we attempt to discover the OpenShift route. If that route is not reachable, it might be required to `port-forward` the service and pass that via the `--prom` option.*

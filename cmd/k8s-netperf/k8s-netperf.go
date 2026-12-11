package main

import (
	"bytes"
	"context"
	encodeJson "encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/cloud-bulldozer/go-commons/v2/indexers"
	ocpmetadata "github.com/cloud-bulldozer/go-commons/v2/ocp-metadata"
	cmdVersion "github.com/cloud-bulldozer/go-commons/v2/version"
	"github.com/cloud-bulldozer/k8s-netperf/pkg/archive"
	"github.com/cloud-bulldozer/k8s-netperf/pkg/config"
	"github.com/cloud-bulldozer/k8s-netperf/pkg/drivers"
	"github.com/cloud-bulldozer/k8s-netperf/pkg/k8s"
	kubevirtv1 "github.com/cloud-bulldozer/k8s-netperf/pkg/kubevirt/client-go/clientset/versioned/typed/core/v1"
	log "github.com/cloud-bulldozer/k8s-netperf/pkg/logging"
	"github.com/cloud-bulldozer/k8s-netperf/pkg/metrics"
	result "github.com/cloud-bulldozer/k8s-netperf/pkg/results"
	"github.com/cloud-bulldozer/k8s-netperf/pkg/sample"
	"github.com/cloud-bulldozer/k8s-netperf/pkg/virtctl"
	"github.com/distribution/reference"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const index = "k8s-netperf"
const retry = 3

var (
	cfgfile           string
	nl                bool
	clean             bool
	netperf           bool
	iperf3            bool
	uperf             bool
	ibWriteBw         string
	udnl2             bool
	udnl3             bool
	cudn              string
	udnPluginBinding  string
	acrossAZ          bool
	full              bool
	hostNetOnly       bool
	pod               bool
	vm                bool
	image             string
	vmimage           string
	useVirtctl        bool
	debug             bool
	bridge            string
	bridgeNetwork     string
	bridgeNamespace   string
	sriov             string
	sriovNodeSelector string
	macvlan           string
	localnet          string
	localnetConfig    string
	promURL           string
	id                string
	searchURL         string
	showMetrics       bool
	tcpt              float64
	json              bool
	version           bool
	csvArchive        bool
	searchIndex       string
	serverIPAddr      string
	serverKubeconfig  string
	serverDomain      string
	serverPromURL     string
	sockets           uint32
	cores             uint32
	threads           uint32
	podCPU            string
	podMemory         string
	readyTimeout      time.Duration
	privileged        bool
	annotations       []string
	workloadLabels    []string
)

var rootCmd = &cobra.Command{
	Use:   "k8s-netperf",
	Short: "A tool to run network performance tests in Kubernetes cluster",
	PreRun: func(cmd *cobra.Command, args []string) {
		log.Infof("Starting k8s-netperf (%s@%s)", cmdVersion.Version, cmdVersion.GitCommit)
	},
	Run: func(cmd *cobra.Command, args []string) {
		var sr result.ScenarioResults
		if version {
			fmt.Println("Version:", cmdVersion.Version)
			fmt.Println("Git Commit:", cmdVersion.GitCommit)
			fmt.Println("Build Date:", cmdVersion.BuildDate)
			fmt.Println("Go Version:", cmdVersion.GoVersion)
			fmt.Println("OS/Arch:", cmdVersion.OsArch)
			os.Exit(0)
		}
		// Check if ibWriteBw flag was set and has a valid value
		ibWriteBwEnabled := cmd.Flags().Changed("ib-write-bw")
		if ibWriteBwEnabled && strings.TrimSpace(ibWriteBw) == "" {
			log.Fatalf("😭 --ib-write-bw requires nic:gid parameter (e.g., --ib-write-bw=mlx5_0:0)")
		}
		workloadAnnotations, err := parseAnnotations(annotations)
		if err != nil {
			log.Fatal(err)
		}
		labels, err := parseLabels(workloadLabels)
		if err != nil {
			log.Fatal(err)
		}
		if err := validateImage(image); err != nil {
			log.Fatal(err)
		}
		if cmd.Flags().Changed("image") && !pod && serverIPAddr == "" {
			log.Warn("⚠️  --image only applies to benchmark pods; VM workloads use --vm-image")
		}

		if !uperf && !netperf && !iperf3 && !ibWriteBwEnabled {
			log.Fatalf("😭 At least one driver needs to be enabled")
		}
		if readyTimeout <= 0 {
			log.Fatalf("😭 --ready-timeout must be greater than zero, got %s", readyTimeout)
		}
		compute, err := parseCompute(podCPU, podMemory)
		if err != nil {
			log.Fatal(err)
		}
		if len(compute) > 0 && !pod && serverIPAddr == "" {
			log.Warn("⚠️  --cpu and --memory only apply to benchmark pods; VM workloads use --sockets, --cores and --threads")
		}
		if acrossAZ && serverIPAddr != "" {
			log.Fatal("😭 --across cannot be used with --serverIP: the external server's zone is unknown")
		}
		// Validate mutually exclusive UDN flags
		if udnl2 && udnl3 {
			log.Fatal("flags --udnl2 and --udnl3 are mutually exclusive; please set only one")
		}
		if cudn != "" && (udnl2 || udnl3) {
			log.Fatal("flags --cudn and --udnl2/--udnl3 are mutually exclusive; please set only one")
		}
		if ibWriteBwEnabled && (!privileged || !hostNetOnly) {
			log.Fatalf("😭 ib_write_bw driver requires both --privileged and --hostNet flags")
		}
		if ibWriteBwEnabled && (udnl2 || udnl3 || cudn != "") {
			log.Fatalf("😭 ib_write_bw driver cannot be used with UDN flags (--udnl2, --udnl3, --cudn)")
		}
		if ibWriteBwEnabled && vm {
			log.Fatalf("😭 ib_write_bw driver cannot be used with --vm flag")
		}
		if ibWriteBwEnabled && bridge != "" {
			log.Fatalf("😭 ib_write_bw driver cannot be used with --bridge flag")
		}
		if sriov != "" && bridge != "" {
			log.Fatalf("😭 --sriov and --bridge are mutually exclusive")
		}
		if sriov != "" && ibWriteBwEnabled {
			log.Fatalf("😭 --sriov and --ib-write-bw are mutually exclusive")
		}
		if sriov != "" && (udnl2 || udnl3 || cudn != "") {
			log.Fatalf("😭 --sriov cannot be used with UDN flags (--udnl2, --udnl3, --cudn)")
		}
		if sriov != "" && hostNetOnly {
			log.Fatalf("😭 --sriov cannot be used with --hostNet")
		}
		if sriov != "" && vm && pod {
			log.Fatalf("😭 --sriov with --vm requires --pod=false. Pod SR-IOV uses deviceType netdevice while VM SR-IOV uses vfio-pci — they cannot share the same VFs.")
		}
		if macvlan != "" && bridge != "" {
			log.Fatalf("😭 --macvlan and --bridge are mutually exclusive")
		}
		if macvlan != "" && sriov != "" {
			log.Fatalf("😭 --macvlan and --sriov are mutually exclusive")
		}
		if macvlan != "" && ibWriteBwEnabled {
			log.Fatalf("😭 --macvlan and --ib-write-bw are mutually exclusive")
		}
		if macvlan != "" && (udnl2 || udnl3 || cudn != "") {
			log.Fatalf("😭 --macvlan cannot be used with UDN flags (--udnl2, --udnl3, --cudn)")
		}
		if macvlan != "" && hostNetOnly {
			log.Fatalf("😭 --macvlan cannot be used with --hostNet")
		}
		if macvlan != "" && vm {
			log.Fatalf("😭 --macvlan cannot be used with --vm")
		}
		if localnet != "" && !vm {
			log.Fatalf("😭 --localnet requires --vm")
		}
		if localnet != "" && pod {
			log.Fatalf("😭 --localnet requires --pod=false")
		}
		if localnet != "" && bridge != "" {
			log.Fatalf("😭 --localnet and --bridge are mutually exclusive")
		}
		if localnet != "" && sriov != "" {
			log.Fatalf("😭 --localnet and --sriov are mutually exclusive")
		}
		if localnet != "" && macvlan != "" {
			log.Fatalf("😭 --localnet and --macvlan are mutually exclusive")
		}
		if localnet != "" && ibWriteBwEnabled {
			log.Fatalf("😭 --localnet and --ib-write-bw are mutually exclusive")
		}
		if localnet != "" && cudn != "" {
			log.Fatalf("😭 --localnet and --cudn are mutually exclusive")
		}
		if localnet != "" && (udnl2 || udnl3) {
			log.Fatalf("😭 --localnet cannot be used with UDN flags (--udnl2, --udnl3)")
		}
		if localnet != "" && hostNetOnly {
			log.Fatalf("😭 --localnet cannot be used with --hostNet")
		}
		crossCluster := serverKubeconfig != ""
		xcDomain, err := validateCrossClusterFlags(crossClusterFlagsFromGlobals(ibWriteBwEnabled))
		if err != nil {
			log.Fatal(err)
		}

		// If a specific driver is explicitly requested, disable the default netperf driver
		if (iperf3 || uperf || ibWriteBwEnabled) && !cmd.Flags().Changed("netperf") {
			netperf = false
		}
		uid := ""
		if id != "" {
			uid = id
		} else {
			u := uuid.New()
			uid = u.String()
		}

		if json {
			log.SetError()
		}

		if debug {
			log.SetDebug()
		}

		searchIndexName := index
		if searchIndex != "" {
			searchIndexName = searchIndex
		}
		var esClient *indexers.Indexer
		if searchURL != "" {
			var err error
			esClient, err = archive.Connect(searchURL, searchIndexName, true)
			if err != nil {
				log.Fatal(err)
			}
		}

		cfg, err := config.ParseConf(cfgfile)
		if err != nil {
			cf, err := config.ParseV2Conf(cfgfile)
			if err != nil {
				log.Fatal(err)
			}
			cfg = cf
		}
		if crossCluster {
			if err := validateCrossClusterConfigs(cfg, xcDomain, netperf); err != nil {
				log.Fatal(err)
			}
		}
		// Read in k8s config
		kconfig := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
			clientcmd.NewDefaultClientConfigLoadingRules(),
			&clientcmd.ConfigOverrides{})
		rconfig, err := kconfig.ClientConfig()
		if err != nil {
			log.Fatal(err)
		}
		client, err := kubernetes.NewForConfig(rconfig)
		if err != nil {
			log.Fatal(err)
		}
		var metadataAgent *ocpmetadata.Metadata
		clusterInfo := ocpmetadata.ClusterInfo{}
		clusterInfoDegraded := false
		if meta, err := ocpmetadata.NewMetadata(rconfig); err == nil {
			metadataAgent = &meta
			info, infoErr := metadataAgent.GetClusterInfo()
			clusterInfo = info
			if infoErr != nil {
				clusterInfoDegraded = true
				log.Warnf("Cluster info discovery degraded: %v", infoErr)
			}
		} else {
			log.Warnf("Cluster metadata client unavailable: %v", err)
		}
		var server *serverCluster
		var lifecycle *crossClusterLifecycle
		if crossCluster {
			server, err = connectServerCluster(serverKubeconfig)
			if err != nil {
				log.Fatal(err)
			}
			if server.restConfig.Host == rconfig.Host {
				log.Warnf("⚠️ --server-kubeconfig points at the same API server as the client cluster (%s): traffic will not leave that cluster", rconfig.Host)
			}
			lifecycle = startCrossCluster(client, server.clientSet, clean, uid)
			if clean {
				defer func() {
					if r := recover(); r != nil {
						_ = lifecycle.StopAndClean()
						lifecycle.waitIfSignaled()
						panic(r)
					}
				}()
			}
		} else if clean {
			cleanup(client, rconfig)
		}
		s := config.PerfScenarios{
			HostNetwork:     full || hostNetOnly,
			HostNetworkOnly: hostNetOnly,
			NodeLocal:       nl,
			AcrossAZ:        acrossAZ,
			RestConfig:      *rconfig,
			Configs:         cfg,
			Image:           image,
			ClientSet:       client,
			BridgeNetwork:   bridge,
			BridgeNamespace: bridgeNamespace,
			SriovNetwork:    sriov,
			MacvlanNetwork:  macvlan,
			LocalnetNetwork: localnet,
			Cudn:            cudn != "",
			IbWriteBwParams: ibWriteBw,
			Sockets:         sockets,
			Cores:           cores,
			Threads:         threads,
			Compute:         compute,
			ReadyTimeout:    readyTimeout,
			Privileged:      privileged,
			Annotations:     workloadAnnotations,
			Labels:          labels,
		}
		if serverIPAddr != "" {
			s.ExternalServer = true
		}
		if crossCluster {
			s.CrossCluster = true
			s.ServerDomain = xcDomain
			s.ServerClientSet = server.clientSet
		} else {
			// Get node count
			nodes, err := client.CoreV1().Nodes().List(context.TODO(), metav1.ListOptions{LabelSelector: "node-role.kubernetes.io/worker="})
			if err != nil {
				log.Fatal(err)
			}
			if !s.NodeLocal && len(nodes.Items) < 2 {
				log.Error("Node count too low to run pod to pod across nodes.")
				log.Error("To run k8s-netperf on a single node deployment pass -local.")
				log.Error("	$ k8s-netperf --local")
				os.Exit(1)
			}
		}

		pcon, pavail := connectPrometheus(metadataAgent, clusterInfo.Metadata.Distribution, clusterInfoDegraded, promURL, "")
		serverPcon, serverPavail := pcon, pavail
		if crossCluster {
			serverPcon, serverPavail = connectPrometheus(server.metadataAgent, server.info.Metadata.Distribution, server.infoDegraded, serverPromURL, "server cluster")
		}

		// Build the namespace and create the sa account
		if crossCluster {
			if err := lifecycle.createInfra(); err != nil {
				log.Fatal(err)
			}
		} else {
			err = k8s.BuildInfra(client, udnl2 || udnl3, uid)
			if err != nil {
				log.Error(err)
				os.Exit(1)
			}
		}

		if udnl2 || udnl3 {
			s.Udn = true
			// Create a dynamic client
			dynClient, err := dynamic.NewForConfig(rconfig)
			if err != nil {
				log.Error(err)
			}
			s.DClient = dynClient
			if udnl2 {
				err = k8s.DeployL2Udn(dynClient)
			} else if udnl3 {
				err = k8s.DeployL3Udn(dynClient)
			}
			if err != nil {
				log.Error(err)
				os.Exit(1)
			}
		} else if cudn != "" {
			s.Cudn = true
			dynClient, err := dynamic.NewForConfig(rconfig)
			if err != nil {
				log.Error(err)
			}
			err = k8s.DeployCUDN(dynClient, cudn)
			if err != nil {
				log.Error(err)
				os.Exit(1)
			}
		}

		s.Pod = pod
		if vm {
			s.VM = true
			s.VMImage = vmimage
			s.UseVirtctl = useVirtctl
			// Create a dynamic client
			if s.DClient == nil {
				dynClient, err := dynamic.NewForConfig(rconfig)
				if err != nil {
					log.Error(err)
				}
				s.DClient = dynClient
			}
			kclient, err := kubevirtv1.NewForConfig(rconfig)
			if err != nil {
				log.Error(err)
			}
			s.KClient = kclient
			if bridge != "" {
				err := k8s.DeployNADBridge(s.DClient, bridge)
				if err != nil {
					log.Error(err)
				}
				s.BridgeServerNetwork, s.BridgeClientNetwork, err = parseNetworkConfig(bridgeNetwork)
				if err != nil {
					log.Error(err)
				}
			}
			if localnet != "" {
				s.LocalnetServerNetwork, s.LocalnetClientNetwork, err = parseLocalnetNetworkConfig(localnetConfig)
				if err != nil {
					log.Fatalf("Failed to parse localnet config: %v", err)
				}
				log.Debugf("Localnet parsed: serverNetwork=%s, clientNetwork=%s", s.LocalnetServerNetwork, s.LocalnetClientNetwork)
				if s.DClient == nil {
					log.Fatal("Failed to create dynamic client for localnet CUDN deployment")
				}
				err = k8s.DeployLocalnetCUDN(s.DClient, localnet)
				if err != nil {
					log.Error(err)
					os.Exit(1)
				}
			}
			if s.Udn {
				s.UdnPluginBinding = udnPluginBinding
			}
		}

		// Validate bridge network configuration before creating pods
		if bridge != "" && !vm {
			// Create dynamic client for validation if not already created
			var dynClient dynamic.Interface
			if s.DClient != nil {
				dynClient = s.DClient
			} else {
				dynClient, err = dynamic.NewForConfig(rconfig)
				if err != nil {
					log.Fatalf("Failed to create dynamic client for bridge validation: %v", err)
				}
			}

			err = k8s.ValidateBridgeNetwork(client, dynClient, bridge, bridgeNamespace)
			if err != nil {
				log.Fatalf("Bridge network validation failed: %v", err)
			}
		}

		// Deploy SR-IOV resources if requested
		if sriov != "" {
			if s.DClient == nil {
				dynClient, err := dynamic.NewForConfig(rconfig)
				if err != nil {
					log.Fatalf("Failed to create dynamic client for SR-IOV: %v", err)
				}
				s.DClient = dynClient
			}
			err = k8s.DeploySriovOperatorConfig(s.DClient, sriovNodeSelector)
			if err != nil {
				log.Fatal(err)
			}
			err = k8s.DeploySriovPolicy(s.DClient, sriov, sriovNodeSelector, vm)
			if err != nil {
				log.Fatal(err)
			}
			err = k8s.DeploySriovNetwork(s.DClient, sriov)
			if err != nil {
				log.Fatal(err)
			}
			err = k8s.WaitForSriovNad(s.DClient)
			if err != nil {
				log.Fatal(err)
			}
		}

		// Deploy MACVLAN NAD if requested
		if macvlan != "" {
			if s.DClient == nil {
				dynClient, err := dynamic.NewForConfig(rconfig)
				if err != nil {
					log.Fatalf("Failed to create dynamic client for MACVLAN: %v", err)
				}
				s.DClient = dynClient
			}
			err = k8s.DeployNADMacvlan(s.DClient, macvlan)
			if err != nil {
				log.Fatal(err)
			}
		}

		// Determine requested drivers BEFORE building SUT
		var requestedDrivers []string
		if netperf {
			requestedDrivers = append(requestedDrivers, "netperf")
		}
		if uperf {
			requestedDrivers = append(requestedDrivers, "uperf")
		}
		if iperf3 {
			requestedDrivers = append(requestedDrivers, "iperf3")
		}
		if ibWriteBwEnabled {
			requestedDrivers = append(requestedDrivers, "ib_write_bw")
		}

		// Set requested drivers BEFORE BuildSUT
		s.RequestedDrivers = requestedDrivers

		// Debug: Print requested drivers
		log.Debugf("🔥 Requested drivers: %v", requestedDrivers)
		log.Debugf("🔥 netperf=%v, iperf3=%v, uperf=%v, ibWriteBw=%v", netperf, iperf3, uperf, ibWriteBwEnabled)

		// Build the SUT (Deployments)
		if crossCluster {
			err = lifecycle.create([]int{clientClusterIdx, serverClusterIdx}, func(ctx context.Context) error {
				return k8s.BuildCrossClusterSUT(ctx, client, server.clientSet, &s)
			})
		} else {
			err = k8s.BuildSUT(client, &s)
		}
		if err != nil {
			log.Fatal(err)
		}
		if err := k8s.VerifyGuaranteedQoS(&s); err != nil {
			log.Fatal(err)
		}

		sr.Version = cmdVersion.Version
		sr.GitCommit = cmdVersion.GitCommit
		// Inferred zone placement for results; executeWorkload reports --across (s.AcrossAZ) first.
		var inferredAcrossAZ bool
		if crossCluster {
			// Zone labels of independent clusters are not comparable, so inferredAcrossAZ stays false.
			log.Infof("🌐 Cross-cluster run: client cluster %s (node %s), server cluster %s (node %s), Service domain %q", rconfig.Host, s.ClientNodeInfo.NodeName, server.restConfig.Host, s.ServerNodeInfo.NodeName, xcDomain)
		} else {
			lz, zones, err := k8s.GetZone(client)
			if s.NodeLocal || err != nil || len(zones) == 0 {
				inferredAcrossAZ = false
			} else {
				nodesInZone := zones[lz]
				inferredAcrossAZ = nodesInZone <= 1
			}
		}
		time.Sleep(5 * time.Second) // Wait some seconds to ensure service is ready

		// Run pod tests if enabled
		if s.Pod {
			for _, nc := range s.Configs {
				// Determine the metric for the test
				metric := string("OP/s")
				if strings.Contains(nc.Profile, "STREAM") {
					metric = "Mb/s"
				}
				nc.Metric = metric
				nc.AcrossAZ = inferredAcrossAZ
				// No need to run hostNetwork through Service.
				for _, driver := range requestedDrivers {
					if s.HostNetwork && !nc.Service {
						pr, ok := executeWorkload(nc, s, true, driver, false)
						if ok {
							sr.Results = append(sr.Results, pr)
						}
					}
					// Skip podNetwork tests if hostNetOnly is enabled
					if !hostNetOnly {
						pr, ok := executeWorkload(nc, s, false, driver, false)
						if ok {
							sr.Results = append(sr.Results, pr)
						}
					}
				}
			}
		}

		// Run VM tests if enabled
		if s.VM {
			sr.Virt = true
			if s.UseVirtctl {
				log.Info("Connecting to VMI using virtctl")
			} else {
				log.Info("Connecting via ssh to the VMI")
			}

			// Use the new unified connection method
			vmClient, err := k8s.ConnectToVM(&s)
			if err != nil {
				log.Fatal(err)
			}
			s.VMClientExecutor = vmClient

			for _, nc := range s.Configs {
				// Determine the metric for the test
				metric := string("OP/s")
				if strings.Contains(nc.Profile, "STREAM") {
					metric = "Mb/s"
				}
				nc.Metric = metric
				nc.AcrossAZ = inferredAcrossAZ
				// No need to run hostNetwork through Service.
				for _, driver := range requestedDrivers {
					if s.HostNetwork && !nc.Service {
						log.Info("VM does not support hostNetwork option... skiping")
					}
					// Skip podNetwork tests if hostNetOnly is enabled
					if !hostNetOnly {
						pr, ok := executeWorkload(nc, s, false, driver, true)
						if ok {
							sr.Results = append(sr.Results, pr)
						}
					}
				}
			}
		}

		// Each side is queried from its own cluster's Prometheus; same-cluster runs use one.
		clientEligible, serverEligible := pavail, pavail
		if crossCluster {
			clientEligible, serverEligible = crossClusterPromEligibility(context.Background(), pavail, pcon.URL, serverPavail, serverPcon.URL, client, server.clientSet, s.ClientNodeInfo, s.ServerNodeInfo)
		}
		if clientEligible || serverEligible {
			for i, npr := range sr.Results {
				if len(npr.ClientNodeInfo.NodeName) > 0 && len(npr.ServerNodeInfo.NodeName) > 0 {
					if clientEligible {
						clientCPU, err := metrics.QueryNodeCPU(npr.ClientNodeInfo, pcon, npr.StartTime, npr.EndTime)
						if err != nil {
							log.Warnf("Client node CPU metrics were not collected; archiving zero clientCPU with clientCPUCollected=false: node=%s profile=%s messageSize=%d parallelism=%d service=%t sameNode=%t: %v", npr.ClientNodeInfo.NodeName, npr.Profile, npr.MessageSize, npr.Parallelism, npr.Service, npr.SameNode, err)
						} else {
							sr.Results[i].ClientMetrics = clientCPU
							sr.Results[i].ClientCPUCollected = true
						}
					}
					if serverEligible {
						serverCPU, err := metrics.QueryNodeCPU(npr.ServerNodeInfo, serverPcon, npr.StartTime, npr.EndTime)
						if err != nil {
							log.Warnf("Server node CPU metrics were not collected; archiving zero serverCPU with serverCPUCollected=false: node=%s profile=%s messageSize=%d parallelism=%d service=%t sameNode=%t: %v", npr.ServerNodeInfo.NodeName, npr.Profile, npr.MessageSize, npr.Parallelism, npr.Service, npr.SameNode, err)
						} else {
							sr.Results[i].ServerMetrics = serverCPU
							sr.Results[i].ServerCPUCollected = true
						}
					}
					if clientEligible {
						vswitchCPU := metrics.VSwitchCPU(npr.ClientNodeInfo, pcon, npr.StartTime, npr.EndTime, &sr.Results[i].ClientMetrics)
						vswitchMem := metrics.VSwitchMem(npr.ClientNodeInfo, pcon, npr.StartTime, npr.EndTime, &sr.Results[i].ClientMetrics)
						sr.Results[i].ClientVSwitchCollected = vswitchCPU && vswitchMem
					}
					if serverEligible {
						vswitchCPU := metrics.VSwitchCPU(npr.ServerNodeInfo, serverPcon, npr.StartTime, npr.EndTime, &sr.Results[i].ServerMetrics)
						vswitchMem := metrics.VSwitchMem(npr.ServerNodeInfo, serverPcon, npr.StartTime, npr.EndTime, &sr.Results[i].ServerMetrics)
						sr.Results[i].ServerVSwitchCollected = vswitchCPU && vswitchMem
					}
					if clientEligible {
						sr.Results[i].ClientPodCPU, _ = metrics.TopPodCPU(npr.ClientNodeInfo, pcon, npr.StartTime, npr.EndTime)
					}
					if serverEligible {
						sr.Results[i].ServerPodCPU, _ = metrics.TopPodCPU(npr.ServerNodeInfo, serverPcon, npr.StartTime, npr.EndTime)
					}
					if clientEligible {
						sr.Results[i].ClientPodMem, _ = metrics.TopPodMem(npr.ClientNodeInfo, pcon, npr.StartTime, npr.EndTime)
					}
					if serverEligible {
						sr.Results[i].ServerPodMem, _ = metrics.TopPodMem(npr.ServerNodeInfo, serverPcon, npr.StartTime, npr.EndTime)
					}
				}
			}
		}
		sr.ClientPromEligible = clientEligible
		sr.ServerPromEligible = serverEligible

		sr.ClusterMetadata = clusterInfo.Metadata
		if crossCluster {
			sr.ServerCluster = &result.ServerCluster{
				APIServer: server.restConfig.Host,
				Domain:    xcDomain,
				Metadata:  server.info.Metadata,
			}
		}

		shortReg, _ := regexp.Compile(`([0-9]\.[0-9]+)-*`)
		short := shortReg.FindString(sr.OCPVersion)
		sr.OCPShortVersion = short

		// Kernel and MTU come from an unfiltered query; skip them when Prometheus may hold two clusters.
		if pavail && !crossCluster {
			node := metrics.NodeDetails(pcon)
			sr.Kernel = node.Metric.Kernel
			mtu, err := metrics.NodeMTU(pcon)
			if err == nil {
				sr.MTU = mtu
			}
		}

		if !json {
			result.ShowStreamResult(sr)
			result.ShowRRResult(sr)
			result.ShowLatencyResult(sr)
			result.ShowSpecificResults(sr)
			if showMetrics {
				result.ShowNodeCPU(sr)
				result.ShowPodCPU(sr)
				result.ShowPodMem(sr)
			}
		} else {
			err = archive.WriteJSONResult(sr)
			if err != nil {
				log.Error(err)
			}
		}
		if csvArchive {
			if err := archive.WriteCSVResult(sr); err != nil {
				log.Fatal(err)
			}
			if clientEligible || serverEligible {
				if err := archive.WritePromCSVResult(sr); err != nil {
					log.Fatal(err)
				}
			}
			if err := archive.WriteSpecificCSV(sr); err != nil {
				log.Fatal(err)
			}
		}

		if searchURL != "" {
			jdocs, err := archive.BuildDocs(sr, uid)
			if err != nil {
				log.Fatal(err)
			}
			log.Infof("Indexing [%d] documents in %s with UUID %s", len(jdocs), searchIndexName, uid)
			resp, err := (*esClient).Index(jdocs, indexers.IndexingOpts{})
			if err != nil {
				log.Error(err.Error())
			} else {
				log.Info(resp)
			}
		}
		// Initially we are just checking against TCP_STREAM results.
		retCode := 0
		if !hostNetOnly && result.CheckHostResults(sr) {
			diffs, err := result.TCPThroughputDiff(&sr)
			if err != nil {
				log.Error("Unable to calculate difference between HostNetwork and PodNetwork")
				retCode = 1
			} else {
				for _, diff := range diffs {
					if tcpt < diff.Result {
						log.Errorf("😥 TCP Single Stream (Message Size : %d) percent difference when comparing hostNetwork to podNetwork is greater than %.1f percent (%.1f percent) for %d streams", diff.MessageSize, tcpt, diff.Result, diff.Streams)
						retCode = 1
					}
				}
			}
		}
		if crossCluster {
			if clean {
				if err := lifecycle.StopAndClean(); err != nil {
					retCode = 1
				}
				lifecycle.waitIfSignaled()
			}
		} else if clean {
			cleanup(client, rconfig)
		}
		// Cleanup extracted virtctl binary if any
		if err := virtctl.CleanupExtractedBinary(); err != nil {
			log.Debugf("Failed to cleanup extracted virtctl binary: %v", err)
		}
		os.Exit(retCode)
	},
}

var managedAnnotationKeys = map[string]struct{}{
	"sidecar.istio.io/inject":           {},
	"k8s.v1.cni.cncf.io/networks":       {},
	"k8s.v1.cni.cncf.io/network-status": {},
	"k8s.ovn.org/pod-networks":          {},
}

// managedLabelKeys are used to locate benchmark workloads and must remain under tool control.
var managedLabelKeys = map[string]struct{}{
	"app":  {},
	"role": {},
}

// parseCompute returns the request and limit for every benchmark container. Both flags are
// required: a pod is Guaranteed only when CPU and memory requests equal limits.
func parseCompute(cpu, memory string) (corev1.ResourceList, error) {
	if cpu == "" && memory == "" {
		return nil, nil
	}
	if cpu == "" || memory == "" {
		return nil, fmt.Errorf("--cpu and --memory must be set together; the Guaranteed QoS class needs both CPU and memory requests equal to limits")
	}
	compute := corev1.ResourceList{}
	for _, r := range []struct {
		flag, value string
		name        corev1.ResourceName
	}{{"--cpu", cpu, corev1.ResourceCPU}, {"--memory", memory, corev1.ResourceMemory}} {
		quantity, err := resource.ParseQuantity(r.value)
		if err != nil {
			return nil, fmt.Errorf("invalid %s %q: %v", r.flag, r.value, err)
		}
		if quantity.Sign() <= 0 {
			return nil, fmt.Errorf("%s %q must be greater than zero", r.flag, r.value)
		}
		compute[r.name] = quantity
	}
	if !isWhole(compute[corev1.ResourceMemory]) {
		return nil, fmt.Errorf("--memory %q must be a whole number of bytes", memory)
	}
	if cpuQuantity := compute[corev1.ResourceCPU]; cpuQuantity.Cmp(*resource.NewMilliQuantity(cpuQuantity.MilliValue(), cpuQuantity.Format)) != 0 {
		return nil, fmt.Errorf("--cpu %q must be a whole number of millicores (1m is the finest CPU unit Kubernetes supports)", cpu)
	}
	if !isWhole(compute[corev1.ResourceCPU]) {
		log.Warnf("⚠️  --cpu %s is not a whole number of CPUs: the pods are Guaranteed, but only whole CPUs are eligible for exclusive CPUs under the static CPU Manager policy", cpu)
	}
	return compute, nil
}

func isWhole(quantity resource.Quantity) bool {
	return quantity.Cmp(*resource.NewQuantity(quantity.Value(), quantity.Format)) == 0
}

// validateImage fails a malformed --image early instead of leaving pods stuck pulling it.
func validateImage(image string) error {
	if _, err := reference.ParseNormalizedNamed(image); err != nil {
		return fmt.Errorf("invalid --image %q: %v; expected repo[:tag] or repo@sha256:<digest>", image, err)
	}
	return nil
}

func parseLabels(values []string) (map[string]string, error) {
	labels := make(map[string]string, len(values))
	for _, value := range values {
		key, labelValue, found := strings.Cut(value, "=")
		if !found || strings.TrimSpace(key) == "" || strings.TrimSpace(labelValue) == "" {
			return nil, fmt.Errorf("invalid --label value %q; expected non-empty KEY=VALUE", value)
		}
		if validationErrors := validation.IsQualifiedName(key); len(validationErrors) != 0 {
			return nil, fmt.Errorf("invalid --label key %q: %s", key, strings.Join(validationErrors, ", "))
		}
		if validationErrors := validation.IsValidLabelValue(labelValue); len(validationErrors) != 0 {
			return nil, fmt.Errorf("invalid --label value %q: %s", labelValue, strings.Join(validationErrors, ", "))
		}
		if _, managed := managedLabelKeys[key]; managed {
			return nil, fmt.Errorf("--label key %q is managed by k8s-netperf", key)
		}
		if _, duplicate := labels[key]; duplicate {
			return nil, fmt.Errorf("duplicate --label key %q", key)
		}
		labels[key] = labelValue
	}
	return labels, nil
}

func parseAnnotations(values []string) (map[string]string, error) {
	annotations := make(map[string]string, len(values))
	for _, value := range values {
		key, annotationValue, found := strings.Cut(value, "=")
		if !found || strings.TrimSpace(key) == "" || strings.TrimSpace(annotationValue) == "" {
			return nil, fmt.Errorf("invalid --annotation value %q; expected non-empty KEY=VALUE", value)
		}
		if validationErrors := validation.IsQualifiedName(key); len(validationErrors) != 0 {
			return nil, fmt.Errorf("invalid --annotation key %q: %s", key, strings.Join(validationErrors, ", "))
		}
		if _, managed := managedAnnotationKeys[key]; managed {
			return nil, fmt.Errorf("--annotation key %q is managed by k8s-netperf", key)
		}
		if _, duplicate := annotations[key]; duplicate {
			return nil, fmt.Errorf("duplicate --annotation key %q", key)
		}
		annotations[key] = annotationValue
	}
	return annotations, nil
}

func applyClusterDistribution(pcon *metrics.PromConnect, distribution string) {
	switch distribution {
	case ocpmetadata.DistributionOpenShift:
		pcon.OpenShift = true
	case ocpmetadata.DistributionMicroShift:
		pcon.MicroShift = true
	}
}

func shouldDiscoverPrometheus(distribution, promURL string, metadataAgentAvailable, clusterInfoDegraded bool) bool {
	if !metadataAgentAvailable {
		return false
	}
	if clusterInfoDegraded {
		return true
	}
	switch distribution {
	case ocpmetadata.DistributionOpenShift:
		// OpenShift --prom often points at a port-forwarded monitoring service
		// and still benefits from discovery for the auth token.
		return true
	case ocpmetadata.DistributionMicroShift, ocpmetadata.DistributionKubernetes:
		return false
	default:
		return promURL == ""
	}
}

func cleanup(client *kubernetes.Clientset, rconfig *rest.Config) {
	if cudn != "" {
		dynClient, err := dynamic.NewForConfig(rconfig)
		if err != nil {
			log.Error(err)
		}
		err = k8s.DestroyCUdn(dynClient, k8s.CudnName)
		if err != nil {
			log.Error(err)
		}
	}
	if sriov != "" {
		dynClient, err := dynamic.NewForConfig(rconfig)
		if err != nil {
			log.Error(err)
		}
		err = k8s.DestroySriovResources(dynClient)
		if err != nil {
			log.Error(err)
		}
	}
	if localnet != "" {
		dynClient, err := dynamic.NewForConfig(rconfig)
		if err != nil {
			log.Errorf("Skipping localnet CUDN cleanup: failed to create dynamic client: %v", err)
		} else {
			err = k8s.DestroyCUdn(dynClient, k8s.LocalnetCudnName)
			if err != nil {
				log.Error(err)
			}
		}
	}
	err := k8s.DestroyNamespace(client)
	if err != nil {
		log.Error(err)
		os.Exit(1)
	}
}

// Function to parse the JSON from a file and return the IP parts (before '/')
func parseNetworkConfig(jsonFile string) (string, string, error) {

	// Open the JSON file
	file, err := os.Open(jsonFile)
	if err != nil {
		return "", "", fmt.Errorf("error opening file: %v", err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			log.Warnf("Error closing file: %v", err)
		}
	}()

	// Read the file contents
	log.Debugf("Reading BridgeNetwork configuration from JSON file: %s ", jsonFile)
	content, err := io.ReadAll(file)
	if err != nil {
		return "", "", fmt.Errorf("error reading file: %v", err)
	}

	// Create an instance of the struct
	var netConfig config.BridgeNetworkConfig

	// Unmarshal the JSON string into the struct
	err = encodeJson.Unmarshal(content, &netConfig)
	if err != nil {
		return "", "", fmt.Errorf("error parsing JSON: %v", err)
	}

	// Extract the IP parts (before '/')
	serverIP := netConfig.BridgeServerNetwork
	clientIP := netConfig.BridgeClientNetwork

	// Return the extracted IPs
	return serverIP, clientIP, nil
}

func parseLocalnetNetworkConfig(jsonFile string) (string, string, error) {
	file, err := os.Open(jsonFile)
	if err != nil {
		return "", "", fmt.Errorf("error opening file: %v", err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			log.Warnf("Error closing file: %v", err)
		}
	}()

	log.Debugf("Reading localnet configuration from JSON file: %s", jsonFile)
	content, err := io.ReadAll(file)
	if err != nil {
		return "", "", fmt.Errorf("error reading file: %v", err)
	}

	var netConfig config.LocalnetNetworkConfig
	err = encodeJson.Unmarshal(content, &netConfig)
	if err != nil {
		return "", "", fmt.Errorf("error parsing JSON: %v", err)
	}
	if err := validateCIDR(netConfig.LocalnetServerNetwork, "localnetServerNetwork"); err != nil {
		return "", "", err
	}
	if err := validateCIDR(netConfig.LocalnetClientNetwork, "localnetClientNetwork"); err != nil {
		return "", "", err
	}

	return netConfig.LocalnetServerNetwork, netConfig.LocalnetClientNetwork, nil
}

func validateCIDR(value, field string) error {
	if value == "" {
		return fmt.Errorf("%s must not be empty", field)
	}
	if _, _, err := net.ParseCIDR(value); err != nil {
		return fmt.Errorf("%s must be a valid CIDR (got %q): %w", field, value, err)
	}
	return nil
}

// uperfService picks the Service of the uperf server a profile talks to: TCP_STREAM_LAT pods use the
// histogram server, whose ports only uperf-histogram-service exposes. VMs run no histogram server.
func uperfService(s config.PerfScenarios, profile string, virt bool) *corev1.Service {
	switch {
	case virt:
		return s.UperfVmService
	case profile == "TCP_STREAM_LAT":
		return s.UperfLatService
	default:
		return s.UperfService
	}
}

// executeWorkload runs the workload and returns (result.Data, bool).
// The bool is true when the result should be recorded and false when
// the selected driver does not support the configured profile.
func executeWorkload(nc config.Config,
	s config.PerfScenarios,
	hostNet bool,
	driverName string, virt bool) (result.Data, bool) {
	serverIP := ""
	var err error
	Client := s.Client
	var driver drivers.Driver
	npr := result.Data{}
	npr.Virt = virt
	if s.CrossCluster {
		serverIP, npr.CrossClusterTarget, err = crossClusterServerAddress(nc, s, driverName)
		if err != nil {
			log.Fatal(err)
		}
		npr.CrossCluster = true
		log.Infof("🎯 Cross-cluster target (%s) for %s: %s", npr.CrossClusterTarget, driverName, serverIP)
	} else if serverIPAddr != "" {
		serverIP = serverIPAddr
		npr.ExternalServer = true
	} else if s.LocalnetNetwork != "" {
		// Prefer localnet over Service so service-enabled configs still exercise the localnet interface.
		if s.LocalnetServerNetwork == "" {
			log.Fatal("localnet server network not configured: ensure localnetNetwork.json is valid when using --localnet")
		}
		serverIP = strings.Split(s.LocalnetServerNetwork, "/")[0]
		log.Debugf("Using localnet network IP: %s", serverIP)
		npr.LocalnetInfo = fmt.Sprintf("localnet/%s", s.LocalnetNetwork)
	} else if nc.Service {
		switch driverName {
		case "iperf3":
			if virt {
				serverIP = s.IperfVmService.Spec.ClusterIP
			} else {
				serverIP = s.IperfService.Spec.ClusterIP
			}
		case "uperf":
			serverIP = uperfService(s, nc.Profile, virt).Spec.ClusterIP
		default:
			if virt {
				serverIP = s.NetperfVmService.Spec.ClusterIP
			} else {
				serverIP = s.NetperfService.Spec.ClusterIP
			}
		}
	} else if s.Udn {
		serverIP, err = k8s.ExtractUdnIp(s.Server.Items[0], k8s.UdnName)
		if err != nil {
			log.Fatal(err)
		}
		// collect UDN info
		if udnl2 {
			npr.UdnInfo = "layer2"
		} else if udnl3 {
			npr.UdnInfo = "layer3"
		}
		if s.VM {
			npr.UdnInfo = npr.UdnInfo + " - " + s.UdnPluginBinding
		}
	} else if s.Cudn {
		serverIP, err = k8s.ExtractUdnIp(s.Server.Items[0], k8s.CudnName)
		if err != nil {
			log.Fatal(err)
		}
		npr.UdnInfo = "Cudn -" + cudn
	} else if s.SriovNetwork != "" {
		if virt {
			serverIP, err = k8s.ExtractSriovIp(s.VMServer.Items[0])
		} else {
			serverIP, err = k8s.ExtractSriovIp(s.Server.Items[0])
		}
		if err != nil {
			log.Fatalf("Failed to extract SR-IOV IP: %v", err)
		}
		log.Debugf("Using SR-IOV network IP: %s", serverIP)
		npr.SriovInfo = fmt.Sprintf("sriov/%s", s.SriovNetwork)
	} else if s.BridgeNetwork != "" {
		if virt {
			// VMs use static bridge IPs from bridgeNetwork.json (loaded via parseNetworkConfig when --vm --bridge)
			if s.BridgeServerNetwork == "" {
				log.Fatal("bridge server network not configured: ensure bridgeNetwork.json is valid when using --vm --bridge")
			}
			serverIP = strings.Split(s.BridgeServerNetwork, "/")[0]
			npr.BridgeInfo = fmt.Sprintf("VM Bridge (%s)", serverIP)
		} else {
			serverIP, err = k8s.ExtractBridgeIp(s.Server.Items[0], s.BridgeNetwork, s.BridgeNamespace)
			if err != nil {
				log.Fatalf("Failed to extract bridge IP: %v", err)
			}
			npr.BridgeInfo = fmt.Sprintf("%s/%s", s.BridgeNamespace, s.BridgeNetwork)
		}
		log.Debugf("Using bridge network IP: %s", serverIP)
	} else if s.MacvlanNetwork != "" {
		serverIP, err = k8s.ExtractMacvlanIp(s.Server.Items[0])
		if err != nil {
			log.Fatalf("Failed to extract MACVLAN IP: %v", err)
		}
		log.Debugf("Using MACVLAN network IP: %s", serverIP)
		npr.MacvlanInfo = fmt.Sprintf("macvlan/%s", s.MacvlanNetwork)
	} else {
		if virt {
			serverIP = s.VMServer.Items[0].Status.PodIP
		} else {
			if hostNet && !s.NodeLocal {
				serverIP = s.ServerHost.Items[0].Status.PodIP
			} else {
				serverIP = s.Server.Items[0].Status.PodIP
			}
		}
	}
	if !s.NodeLocal && !s.ExternalServer {
		if virt {
			Client = s.VMClientAcross
		} else {
			Client = s.ClientAcross
		}
	}
	if hostNet && !s.NodeLocal {
		Client = s.ClientHost
	}
	npr.Config = nc
	npr.Metric = nc.Metric
	npr.Service = nc.Service
	npr.SameNode = s.NodeLocal
	npr.HostNetwork = hostNet
	npr.Virt = virt
	if !virt {
		npr.RequestedPodImage = s.Image
	}
	if s.AcrossAZ {
		npr.AcrossAZ = true
	} else {
		npr.AcrossAZ = nc.AcrossAZ
	}
	if npr.SameNode {
		npr.AcrossAZ = false
	}
	npr.StartTime = time.Now()
	log.Debugf("Executing workloads. hostNetwork is %t, service is %t, externalServer is %t, VM mode is %t", hostNet, nc.Service, npr.ExternalServer, virt)
	driver, err = drivers.NewDriver(driverName, nc)
	if err != nil {
		log.Fatal(err)
	}
	npr.Driver = driverName
	// Check if test is supported
	if !driver.IsTestSupported() {
		log.Warnf("Test %s is not supported with driver %s. Skipping.", nc.Profile, npr.Driver)
		return npr, false
	}
	for i := 0; i < nc.Samples; i++ {
		nr := sample.Sample{}
		r, err := driver.Run(s.ClientSet, s.RestConfig, nc, Client, serverIP, &s, virt)
		if err != nil {
			log.Fatal(err)
		}
		nr, err = driver.ParseResults(&r, nc)
		if err != nil {
			log.Error(err)
			nr, err = rerunSample(retry, func() (bytes.Buffer, error) {
				return driver.Run(s.ClientSet, s.RestConfig, nc, Client, serverIP, &s, virt)
			}, func(r *bytes.Buffer) (sample.Sample, error) {
				return driver.ParseResults(r, nc)
			})
			if err != nil {
				log.Fatalf("%s %s test failed after %d retries: %v", driverName, nc.Profile, retry, err)
			}
		}
		npr.LossSummary = append(npr.LossSummary, float64(nr.LossPercent))
		npr.RetransmitSummary = append(npr.RetransmitSummary, nr.Retransmits)
		npr.TransportMSS = append(npr.TransportMSS, nr.TransportMSS)
		npr.ThroughputSummary = append(npr.ThroughputSummary, nr.Throughput)
		npr.LatencyAvgSummary = append(npr.LatencyAvgSummary, nr.Latency)
		npr.Latency50Summary = append(npr.Latency50Summary, nr.Latency50ptile)
		npr.LatencySummary = append(npr.LatencySummary, nr.Latency99ptile)
	}
	npr.EndTime = time.Now()
	npr.ClientNodeInfo = s.ClientNodeInfo
	npr.ServerNodeInfo = s.ServerNodeInfo

	return npr, true
}

// rerunSample retries a sample up to attempts times. A failed run counts as an attempt,
// so a run that keeps failing (for example on an unreachable cluster) cannot retry forever.
func rerunSample(attempts int, run func() (bytes.Buffer, error), parse func(*bytes.Buffer) (sample.Sample, error)) (sample.Sample, error) {
	var err error
	for try := 0; try < attempts; try++ {
		log.Warn("Rerunning test.")
		var r bytes.Buffer
		if r, err = run(); err != nil {
			log.Error(err)
			continue
		}
		var nr sample.Sample
		if nr, err = parse(&r); err == nil {
			return nr, nil
		}
		log.Error(err)
	}
	return sample.Sample{}, err
}

func main() {
	rootCmd.Flags().StringVar(&cfgfile, "config", "netperf.yml", "K8s netperf Configuration File")
	rootCmd.Flags().BoolVar(&netperf, "netperf", true, "Use netperf as load driver (default true)")
	rootCmd.Flags().BoolVar(&iperf3, "iperf", false, "Use iperf3 as load driver (default false)")
	rootCmd.Flags().BoolVar(&uperf, "uperf", false, "Use uperf as load driver (default false)")
	rootCmd.Flags().StringVar(&ibWriteBw, "ib-write-bw", "", "Use ib_write_bw as load driver, requires nic:gid format (e.g., mlx5_0:0, requires --hostNet)")
	rootCmd.Flags().BoolVar(&clean, "clean", true, "Clean-up resources created by k8s-netperf (default true)")
	rootCmd.Flags().BoolVar(&json, "json", false, "Instead of human-readable output, return JSON to stdout and archive it to a file (default false)")
	rootCmd.Flags().BoolVar(&nl, "local", false, "Run network performance tests with Server-Pods/Client-Pods on the same Node (default false)")
	rootCmd.Flags().BoolVar(&pod, "pod", true, "Run tests using pods (default true)")
	rootCmd.Flags().BoolVar(&vm, "vm", false, "Run tests using Virtual Machines (default false)")
	rootCmd.Flags().StringVar(&image, "image", k8s.DefaultImage, "Benchmark pod image; pin it by digest (repo@sha256:...) to run one known image, pulled only if the node lacks it")
	rootCmd.Flags().StringVar(&vmimage, "vm-image", "quay.io/containerdisks/fedora:39", "Use specified VM image (default quay.io/containerdisks/fedora:39)")
	rootCmd.Flags().BoolVar(&useVirtctl, "use-virtctl", false, "Use virtctl ssh for VM connections instead of traditional SSH (default false)")
	rootCmd.Flags().Uint32Var(&sockets, "sockets", 2, "Number of Sockets for VM (default 2)")
	rootCmd.Flags().Uint32Var(&cores, "cores", 2, "Number of cores for VM (default 2)")
	rootCmd.Flags().Uint32Var(&threads, "threads", 1, "Number of threads for VM (default 1)")
	rootCmd.Flags().StringVar(&podCPU, "cpu", "", "CPU request and limit for every benchmark pod container, e.g. 2 or 500m (requires --memory); requests equal to limits give the pods the Guaranteed QoS class")
	rootCmd.Flags().StringVar(&podMemory, "memory", "", "Memory request and limit for every benchmark pod container, e.g. 2Gi (requires --cpu)")
	rootCmd.Flags().DurationVar(&readyTimeout, "ready-timeout", k8s.DefaultReadyTimeout, "How long to wait for each benchmark Deployment to have a ready pod before failing with the pods' waiting reasons")
	rootCmd.Flags().BoolVar(&acrossAZ, "across", false, "Place the client and server across availability zones (default false)")
	rootCmd.Flags().BoolVar(&full, "all", false, "Run all tests scenarios - hostNet and podNetwork (if possible) (default false)")
	rootCmd.Flags().BoolVar(&hostNetOnly, "hostNet", false, "Run only hostNetwork tests (no podNetwork tests) (default false)")
	rootCmd.Flags().BoolVar(&debug, "debug", false, "Enable debug log (default false)")
	rootCmd.Flags().BoolVar(&udnl2, "udnl2", false, "Create and use a layer2 UDN as a primary network (default false)")
	rootCmd.Flags().BoolVar(&udnl3, "udnl3", false, "Create and use a layer3 UDN as a primary network (default false)")
	rootCmd.Flags().StringVar(&cudn, "cudn", "", "Create and use a Cluster UDN that would be used as a secondary network")
	rootCmd.MarkFlagsMutuallyExclusive("all", "hostNet")
	rootCmd.Flags().StringVar(&udnPluginBinding, "udnPluginBinding", "passt", "UDN with VMs only - the binding method of the UDN interface, select 'passt' or 'l2bridge' (default passt)")
	rootCmd.Flags().StringVar(&bridge, "bridge", "", "Name of the NetworkAttachmentDefinition to be used for bridge interface")
	rootCmd.Flags().StringVar(&bridgeNamespace, "bridgeNamespace", "default", "Namespace of the NetworkAttachmentDefinition for bridge interface (default default)")
	rootCmd.Flags().StringVar(&bridgeNetwork, "bridgeNetwork", "bridgeNetwork.json", "Json file for the VM network defined by the bridge interface - bridge should be enabled (default bridgeNetwork.json)")
	rootCmd.Flags().StringVar(&sriov, "sriov", "", "SR-IOV PF interface name (e.g., ens1f0). Creates SriovNetworkNodePolicy and SriovNetwork CRs. Requires SR-IOV operator.")
	rootCmd.Flags().StringVar(&sriovNodeSelector, "sriov-node-selector", "worker", "Node role label for SR-IOV node selector (default worker)")
	rootCmd.Flags().StringVar(&macvlan, "macvlan", "", "MACVLAN master interface name (e.g., eth0). Creates a MACVLAN NetworkAttachmentDefinition.")
	rootCmd.Flags().StringVar(&localnet, "localnet", "", "OVN localnet external network name (e.g., physnet). VM-only. Creates a Localnet CUDN. Requires --vm --pod=false and OVN-K bridge mapping.")
	rootCmd.Flags().StringVar(&localnetConfig, "localnet-config", "localnetNetwork.json", "JSON file with static IPs for localnet server/client (default localnetNetwork.json)")
	rootCmd.Flags().StringVar(&promURL, "prom", "", "Prometheus URL")
	rootCmd.Flags().StringVar(&id, "uuid", "", "User provided UUID")
	rootCmd.Flags().StringVar(&searchURL, "search", "", "OpenSearch URL, if you have auth, pass in the format of https://user:pass@url:port")
	rootCmd.Flags().StringVar(&searchIndex, "index", "", "OpenSearch Index to save the results to (default k8s-netperf)")
	rootCmd.Flags().BoolVar(&showMetrics, "metrics", false, "Show all system metrics retrieved from prom (default false)")
	rootCmd.Flags().Float64Var(&tcpt, "tcp-tolerance", 10, "Allowed %diff from hostNetwork to podNetwork, anything above tolerance will result in k8s-netperf exiting 1 (default 10)")
	rootCmd.Flags().BoolVar(&version, "version", false, "k8s-netperf version")
	rootCmd.Flags().BoolVar(&csvArchive, "csv", true, "Archive results, cluster and benchmark metrics in CSV files (default true)")
	rootCmd.Flags().StringVar(&serverIPAddr, "serverIP", "", "External Server IP Address")
	rootCmd.Flags().StringVar(&serverKubeconfig, "server-kubeconfig", "", "Kubeconfig of a second cluster to run the server side on (cross-cluster mode); the client stays on the default kubeconfig's cluster")
	rootCmd.Flags().StringVar(&serverDomain, "server-domain", "", "DNS suffix the client cluster uses for the server cluster's Services; service: true entries target <svc>.netperf.svc.<domain> (requires --server-kubeconfig)")
	rootCmd.Flags().StringVar(&serverPromURL, "server-prom", "", "Prometheus URL for the server cluster in cross-cluster mode (discovered on OpenShift)")
	rootCmd.Flags().BoolVar(&privileged, "privileged", false, "Run pods with privileged security context (default false)")
	rootCmd.Flags().StringArrayVar(&annotations, "annotation", nil, "Add KEY=VALUE annotation to benchmark pods and VMIs (repeatable)")
	rootCmd.Flags().StringArrayVar(&workloadLabels, "label", nil, "Add KEY=VALUE label to benchmark pods and VMIs (repeatable)")
	rootCmd.Flags().SortFlags = false
	if err := rootCmd.Execute(); err != nil {
		log.Fatal(err)
	}
}

package archive

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cloud-bulldozer/go-commons/v2/indexers"
	"github.com/cloud-bulldozer/k8s-netperf/pkg/logging"
	"github.com/cloud-bulldozer/k8s-netperf/pkg/metrics"
	result "github.com/cloud-bulldozer/k8s-netperf/pkg/results"
)

const ltcyMetric = "usec"

// Doc struct of the JSON document to be indexed
type Doc struct {
	UUID               string           `json:"uuid"`
	Timestamp          time.Time        `json:"timestamp"`
	HostNetwork        bool             `json:"hostNetwork"`
	Driver             string           `json:"driver"`
	Parallelism        int              `json:"parallelism"`
	Profile            string           `json:"profile"`
	Duration           int              `json:"duration"`
	Service            bool             `json:"service"`
	Local              bool             `json:"local"`
	Virt               bool             `json:"virt"`
	AcrossAZ           bool             `json:"acrossAZ"`
	Samples            int              `json:"samples"`
	Messagesize        int              `json:"messageSize"`
	Burst              int              `json:"burst"`
	Throughput         float64          `json:"throughput"`
	Latency            float64          `json:"latency"`
	TputMetric         string           `json:"tputMetric"`
	LtcyMetric         string           `json:"ltcyMetric"`
	TCPRetransmit      float64          `json:"tcpRetransmits"`
	MinTransportMSS    int              `json:"minTransportMSS,omitempty"` // smallest across streams and samples; netperf TCP only
	UDPLossPercent     float64          `json:"udpLossPercent"`
	ToolVersion        string           `json:"toolVersion"`
	ToolGitCommit      string           `json:"toolGitCommit"`
	Metadata           result.Metadata  `json:"metadata"`
	ServerNodeCPU      metrics.NodeCPU  `json:"serverCPU"`
	ServerCPUCollected bool             `json:"serverCPUCollected"`
	ServerPodCPU       []metrics.PodCPU `json:"serverPods"`
	ServerPodMem       []metrics.PodMem `json:"serverPodsMem"`
	ClientNodeCPU      metrics.NodeCPU  `json:"clientCPU"`
	ClientCPUCollected bool             `json:"clientCPUCollected"`
	ClientPodCPU       []metrics.PodCPU `json:"clientPods"`
	ClientPodMem       []metrics.PodMem `json:"clientPodsMem"`
	Confidence         []float64        `json:"confidence"`
	ServerNodeInfo     metrics.NodeInfo `json:"serverNodeInfo"`
	ClientNodeInfo     metrics.NodeInfo `json:"clientNodeInfo"`
	ServerVSwitchCpu   float64          `json:"serverVswtichCpu"`
	ServerVSwitchMem   float64          `json:"serverVswitchMem"`
	ClientVSwitchCpu   float64          `json:"clientVswtichCpu"`
	ClientVSwiitchMem  float64          `json:"clientVswitchMem"`
	ExternalServer     bool             `json:"externalServer"`
	UdnInfo            string           `json:"udnInfo"`
	BridgeInfo         string           `json:"bridgeInfo"`
	SriovInfo          string           `json:"sriovInfo"`
	MacvlanInfo        string           `json:"macvlanInfo"`
	LocalnetInfo       string           `json:"localnetInfo"`
	RequestedPodImage  string           `json:"requestedPodImage,omitempty"`
	// Cross-cluster fields are always present: false, "" and null for same-cluster runs.
	CrossCluster       bool                  `json:"crossCluster"`
	CrossClusterTarget string                `json:"crossClusterTarget"`
	ServerCluster      *result.ServerCluster `json:"serverCluster"`
}

// Connect returns a client connected to the desired cluster.
func Connect(url, index string, skip bool) (*indexers.Indexer, error) {
	var err error
	var indexer *indexers.Indexer
	indexerConfig := indexers.IndexerConfig{
		Type:               "opensearch",
		Servers:            []string{url},
		Index:              index,
		InsecureSkipVerify: true,
	}
	logging.Infof("📁 Creating indexer: %s", indexerConfig.Type)
	indexer, err = indexers.NewIndexer(indexerConfig)
	if err != nil {
		logging.Errorf("%v indexer: %v", indexerConfig.Type, err.Error())
		return nil, fmt.Errorf("failure while connecting to Opensearch")
	}
	logging.Infof("Connected to : %s ", url)
	return indexer, nil
}

// BuildDocs returns the documents that need to be indexed or an error.
func BuildDocs(sr result.ScenarioResults, uuid string) ([]interface{}, error) {
	time := time.Now().UTC()

	var docs []interface{}
	if len(sr.Results) < 1 {
		return nil, fmt.Errorf("no result documents")
	}
	for _, r := range sr.Results {
		if len(r.Driver) < 1 {
			continue
		}
		var lo, hi float64
		if r.Samples > 1 {
			_, lo, hi = result.ConfidenceInterval(r.ThroughputSummary, 0.95)
		}
		c := []float64{lo, hi}
		d := Doc{
			UUID:               uuid,
			Timestamp:          time,
			ToolVersion:        sr.Version,
			ToolGitCommit:      sr.GitCommit,
			Driver:             r.Driver,
			HostNetwork:        r.HostNetwork,
			Parallelism:        r.Parallelism,
			Profile:            r.Profile,
			Duration:           r.Duration,
			Virt:               r.Virt,
			Samples:            r.Samples,
			Service:            r.Service,
			Local:              r.SameNode,
			ExternalServer:     r.ExternalServer,
			Messagesize:        r.MessageSize,
			Burst:              r.Burst,
			TputMetric:         r.Metric,
			LtcyMetric:         ltcyMetric,
			ServerNodeCPU:      r.ServerMetrics,
			ServerCPUCollected: r.ServerCPUCollected,
			ClientNodeCPU:      r.ClientMetrics,
			ClientCPUCollected: r.ClientCPUCollected,
			ServerPodCPU:       r.ServerPodCPU.Results,
			ServerPodMem:       r.ServerPodMem.MemResults,
			ClientPodMem:       r.ClientPodMem.MemResults,
			ClientPodCPU:       r.ClientPodCPU.Results,
			ClientVSwitchCpu:   r.ClientMetrics.VSwitchCPU,
			ClientVSwiitchMem:  r.ClientMetrics.VSwitchMem,
			ServerVSwitchCpu:   r.ServerMetrics.VSwitchCPU,
			ServerVSwitchMem:   r.ServerMetrics.VSwitchMem,
			Metadata:           sr.Metadata,
			AcrossAZ:           r.AcrossAZ,
			Confidence:         c,
			ClientNodeInfo:     r.ClientNodeInfo,
			ServerNodeInfo:     r.ServerNodeInfo,
			UdnInfo:            r.UdnInfo,
			BridgeInfo:         r.BridgeInfo,
			SriovInfo:          r.SriovInfo,
			MacvlanInfo:        r.MacvlanInfo,
			LocalnetInfo:       r.LocalnetInfo,
			RequestedPodImage:  r.RequestedPodImage,
			CrossCluster:       r.CrossCluster,
			CrossClusterTarget: r.CrossClusterTarget,
			ServerCluster:      sr.ServerCluster,
		}
		UDPLossPercent, e := result.Average(r.LossSummary)
		if e != nil {
			logging.Warn("Unable to process udp loss, setting value to zero")
			d.UDPLossPercent = 0
		} else {
			d.UDPLossPercent = UDPLossPercent
		}
		TCPRetransmit, e := result.Average(r.RetransmitSummary)
		if e != nil {
			logging.Warn("Unable to process tcp retransmits, setting value to zero")
			d.TCPRetransmit = 0
		} else {
			d.TCPRetransmit = TCPRetransmit
		}
		d.MinTransportMSS = result.MinTransportMSS(r)
		Throughput, e := result.Average(r.ThroughputSummary)
		if e != nil {
			logging.Warn("Unable to process throughput, setting value to zero")
			d.Throughput = 0
		} else {
			d.Throughput = Throughput
		}
		Latency, e := result.Average(r.LatencySummary)
		if e != nil {
			logging.Warn("Unable to process latency, setting value to zero")
			d.Latency = 0
		} else {
			d.Latency = Latency
		}
		docs = append(docs, d)
	}
	return docs, nil
}

// Common csv header fields.
func commonCsvHeaderFields() []string {
	return []string{
		"Driver",
		"Profile",
		"Same node",
		"Host Network",
		"VM mode",
		"Service",
		"External Server",
		"Cross Cluster",
		"Cross Cluster Target",
		"Server Cluster",
		"UDN Info",
		"Bridge Info",
		"SR-IOV Info",
		"Macvlan Info",
		"Localnet Info",
		"Duration",
		"Parallelism",
		"# of Samples",
		"Message Size",
		"Burst",
		"Confidence metric - low",
		"Confidence metric - high",
	}
}

func serverClusterAPI(r result.ScenarioResults) string {
	if r.ServerCluster == nil {
		return ""
	}
	return r.ServerCluster.APIServer
}

// Common csv data fields. serverAPI is the server cluster's API server, empty for same-cluster runs.
func commonCsvDataFields(row result.Data, serverAPI string) []string {
	var lo, hi float64
	if row.Samples > 1 {
		_, lo, hi = result.ConfidenceInterval(row.ThroughputSummary, 0.95)
	}
	return []string{
		fmt.Sprint(row.Driver),
		fmt.Sprint(row.Profile),
		fmt.Sprint(row.SameNode),
		fmt.Sprint(row.HostNetwork),
		fmt.Sprint(row.Virt),
		fmt.Sprint(row.Service),
		fmt.Sprint(row.ExternalServer),
		fmt.Sprint(row.CrossCluster),
		row.CrossClusterTarget,
		serverAPI,
		fmt.Sprint(row.UdnInfo),
		fmt.Sprint(row.BridgeInfo),
		fmt.Sprint(row.SriovInfo),
		fmt.Sprint(row.MacvlanInfo),
		fmt.Sprint(row.LocalnetInfo),
		strconv.Itoa(row.Duration),
		strconv.Itoa(row.Parallelism),
		strconv.Itoa(row.Samples),
		strconv.Itoa(row.MessageSize),
		strconv.Itoa(row.Burst),
		strconv.FormatFloat(lo, 'f', -1, 64),
		strconv.FormatFloat(hi, 'f', -1, 64),
	}
}

type promSideRows struct {
	write   bool // any row for this side
	nodeCPU bool
	vswitch bool
}

// promRowsFor keeps every same-cluster row. Cross-cluster runs write a side's rows only if its Prometheus was
// eligible and the metric collected, so missing metrics never look like measured zeros.
func promRowsFor(r result.ScenarioResults, row result.Data) (client, server promSideRows) {
	if !r.IsCrossCluster() {
		all := promSideRows{write: true, nodeCPU: true, vswitch: true}
		return all, all
	}
	client = promSideRows{write: r.ClientPromEligible, nodeCPU: row.ClientCPUCollected, vswitch: row.ClientVSwitchCollected}
	server = promSideRows{write: r.ServerPromEligible, nodeCPU: row.ServerCPUCollected, vswitch: row.ServerVSwitchCollected}
	return client, server
}

// Writes all the mertics to the archive.
func writeArchive(vswitch, cpuarchive, podarchive, podmemarchive *csv.Writer, role string, row result.Data, podResults []metrics.PodCPU, podMem []metrics.PodMem, serverAPI string, rows promSideRows) error {
	if !rows.write {
		return nil
	}
	roleFieldData := []string{role}
	for _, pod := range podResults {
		if err := podarchive.Write(append(append(roleFieldData,
			commonCsvDataFields(row, serverAPI)...),
			pod.Name,
			fmt.Sprintf("%f", pod.Value),
		)); err != nil {
			return fmt.Errorf("failed to write archive to file")
		}
	}
	for _, pod := range podMem {
		if err := podmemarchive.Write(append(append(roleFieldData,
			commonCsvDataFields(row, serverAPI)...),
			pod.Name,
			fmt.Sprintf("%f", pod.Value),
		)); err != nil {
			return fmt.Errorf("failed to write archive to file")
		}
	}

	cpu := row.ClientMetrics
	if role == "Server" {
		cpu = row.ServerMetrics
	}
	if rows.vswitch {
		if err := vswitch.Write(append(append(roleFieldData,
			commonCsvDataFields(row, serverAPI)...),
			fmt.Sprintf("%f", cpu.VSwitchCPU),
			fmt.Sprintf("%f", cpu.VSwitchMem))); err != nil {
			return fmt.Errorf("failed to write archive to file")
		}
	}
	if !rows.nodeCPU {
		return nil
	}
	if err := cpuarchive.Write(append(append(roleFieldData,
		commonCsvDataFields(row, serverAPI)...),
		fmt.Sprintf("%f", cpu.Idle),
		fmt.Sprintf("%f", cpu.User),
		fmt.Sprintf("%f", cpu.System),
		fmt.Sprintf("%f", cpu.Iowait),
		fmt.Sprintf("%f", cpu.Steal),
		fmt.Sprintf("%f", cpu.Softirq),
		fmt.Sprintf("%f", cpu.Irq),
	)); err != nil {
		return fmt.Errorf("failed to write archive to file")
	}
	return nil
}

// WritePromCSVResult writes the prom data in CSV format
func WritePromCSVResult(r result.ScenarioResults) error {
	d := time.Now().Unix()

	vswitchfp, err := os.Create(fmt.Sprintf("vswitch-result-%d.csv", d))
	if err != nil {
		return fmt.Errorf("failed to open vswitch archive file")
	}
	defer func() {
		if err := vswitchfp.Close(); err != nil {
			logging.Warnf("Error closing vswitch file: %v", err)
		}
	}()
	podmemfp, err := os.Create(fmt.Sprintf("podmem-result-%d.csv", d))
	if err != nil {
		return fmt.Errorf("failed to open pod mem archive file")
	}
	defer func() {
		if err := podmemfp.Close(); err != nil {
			logging.Warnf("Error closing podmem file: %v", err)
		}
	}()
	podfp, err := os.Create(fmt.Sprintf("podcpu-result-%d.csv", d))
	if err != nil {
		return fmt.Errorf("failed to open pod cpu archive file")
	}
	defer func() {
		if err := podfp.Close(); err != nil {
			logging.Warnf("Error closing pod file: %v", err)
		}
	}()
	cpufp, err := os.Create(fmt.Sprintf("cpu-result-%d.csv", d))
	if err != nil {
		return fmt.Errorf("failed to open cpu archive file")
	}
	defer func() {
		if err := cpufp.Close(); err != nil {
			logging.Warnf("Error closing cpu file: %v", err)
		}
	}()
	vswitch := csv.NewWriter(vswitchfp)
	defer vswitch.Flush()
	cpuarchive := csv.NewWriter(cpufp)
	defer cpuarchive.Flush()
	podarchive := csv.NewWriter(podfp)
	defer podarchive.Flush()
	podmemarchive := csv.NewWriter(podmemfp)
	defer podmemarchive.Flush()

	roleField := []string{"Role"}
	cpudata := append(append(roleField,
		commonCsvHeaderFields()...),
		"Idle CPU",
		"User CPU",
		"System CPU",
		"IOWait CPU",
		"Steal CPU",
		"SoftIRQ CPU",
		"IRQ CPU",
	)
	poddata := append(append(roleField,
		commonCsvHeaderFields()...),
		"Pod Name",
		"Utilization",
	)
	vswtichdata := append(append(roleField,
		commonCsvHeaderFields()...),
		"CPU Utilization",
		"Memory Utilization",
	)
	if err := cpuarchive.Write(cpudata); err != nil {
		return fmt.Errorf("failed to write cpu archive to file")
	}
	if err := podarchive.Write(poddata); err != nil {
		return fmt.Errorf("failed to write pod archive to file")
	}
	if err := podmemarchive.Write(poddata); err != nil {
		return fmt.Errorf("failed to write pod archive to file")
	}
	if err := vswitch.Write(vswtichdata); err != nil {
		return fmt.Errorf("failed to write vswitch archive to file")
	}
	serverAPI := serverClusterAPI(r)
	for _, row := range r.Results {
		clientRows, serverRows := promRowsFor(r, row)
		if err := writeArchive(vswitch, cpuarchive, podarchive, podmemarchive, "Client", row, row.ClientPodCPU.Results, row.ClientPodMem.MemResults, serverAPI, clientRows); err != nil {
			return err
		}
		if err := writeArchive(vswitch, cpuarchive, podarchive, podmemarchive, "Server", row, row.ServerPodCPU.Results, row.ServerPodMem.MemResults, serverAPI, serverRows); err != nil {
			return err
		}
	}

	return nil
}

// WriteiPerfSpecificCSV
func WriteSpecificCSV(r result.ScenarioResults) error {
	d := time.Now().Unix()
	fp, err := os.Create(fmt.Sprintf("loss-rt-result-%d.csv", d))
	if err != nil {
		return fmt.Errorf("failed to open archive file")
	}
	defer func() {
		if err := fp.Close(); err != nil {
			logging.Warnf("Error closing archive file: %v", err)
		}
	}()
	archive := csv.NewWriter(fp)
	defer archive.Flush()
	iperfdata := append(append([]string{"Type"}, commonCsvHeaderFields()...), "Value")
	if err := archive.Write(iperfdata); err != nil {
		return fmt.Errorf("failed to write result archive to file")
	}
	for _, row := range r.Results {
		if strings.Contains(row.Profile, "UDP_STREAM") {
			loss, _ := result.Average(row.LossSummary)
			header := []string{"UDP Percent Loss"}
			data := append(header, commonCsvDataFields(row, serverClusterAPI(r))...)
			iperfdata = append(data, fmt.Sprintf("%f", loss))
			if err := archive.Write(iperfdata); err != nil {
				return fmt.Errorf("failed to write result archive to file")
			}
		}
		if strings.Contains(row.Profile, "TCP_STREAM") {
			rt, _ := result.Average(row.RetransmitSummary)
			header := []string{"TCP Retransmissions"}
			data := append(header, commonCsvDataFields(row, serverClusterAPI(r))...)
			iperfdata = append(data, fmt.Sprintf("%f", rt))
			if err := archive.Write(iperfdata); err != nil {
				return fmt.Errorf("failed to write result archive to file")
			}
		}
                if strings.Contains(row.Profile, "TCP_CRR") {
                        rt, _ := result.Average(row.RetransmitSummary)
                        header := []string{"TCP Retransmissions"}
                        data := append(header, commonCsvDataFields(row)...)
                        iperfdata = append(data, fmt.Sprintf("%f", rt))
                        if err := archive.Write(iperfdata); err != nil {
				return fmt.Errorf("failed to write result archive to file")
			}
		}
		
	}
	return nil
}

// WriteJSONResult writes the results to a JSON archive and stdout.
func WriteJSONResult(r result.ScenarioResults) error {
	return writeJSONResult(r, os.Stdout, ".")
}

// writeJSONResult writes the results to a JSON archive under outputDir and to the given writer.
func writeJSONResult(r result.ScenarioResults, stdout io.Writer, outputDir string) error {
	docs, err := BuildDocs(r, "k8s-netperf")
	if err != nil {
		return err
	}
	p, err := json.MarshalIndent(docs, " ", "  ")
	if err != nil {
		return err
	}
	p = append(p, '\n')
	path := filepath.Join(outputDir, fmt.Sprintf("result-%d.json", time.Now().Unix()))
	if err := os.WriteFile(path, p, 0o644); err != nil {
		return fmt.Errorf("failed to write JSON result archive: %w", err)
	}
	if _, err := stdout.Write(p); err != nil {
		return fmt.Errorf("failed to write JSON results to stdout: %w", err)
	}
	return nil
}

// WriteCSVResult will write the throughput result to the local filesystem
func WriteCSVResult(r result.ScenarioResults) error {
	d := time.Now().Unix()
	fp, err := os.Create(fmt.Sprintf("result-%d.csv", d))
	if err != nil {
		return fmt.Errorf("failed to open archive file")
	}
	defer func() {
		if err := fp.Close(); err != nil {
			logging.Warnf("Error closing archive file: %v", err)
		}
	}()
	archive := csv.NewWriter(fp)
	defer archive.Flush()

	data := append(commonCsvHeaderFields(),
		"Avg Throughput",
		"Throughput Metric",
		"99%tile Observed Latency",
		"Latency Metric",
		"Requested Pod Image",
		"Min Transport MSS",
	)

	if err := archive.Write(data); err != nil {
		return fmt.Errorf("failed to write result archive to file")
	}
	for _, row := range r.Results {
		avg, _ := result.Average(row.ThroughputSummary)
		lavg, _ := result.Average(row.LatencySummary)
		mss := ""
		if m := result.MinTransportMSS(row); m > 0 {
			mss = fmt.Sprint(m)
		}
		data := append(commonCsvDataFields(row, serverClusterAPI(r)),
			fmt.Sprintf("%f", avg),
			row.Metric,
			fmt.Sprint(lavg),
			"usec",
			row.RequestedPodImage,
			mss,
		)
		if err := archive.Write(data); err != nil {
			return fmt.Errorf("failed to write archive to file")
		}
	}
	return nil
}

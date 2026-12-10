package config

import (
	"fmt"
	"os"
	"regexp"
	"time"

	kubevirtv1 "github.com/cloud-bulldozer/k8s-netperf/pkg/kubevirt/client-go/clientset/versioned/typed/core/v1"
	"github.com/melbahja/goph"
	apiv1 "k8s.io/api/core/v1"

	log "github.com/cloud-bulldozer/k8s-netperf/pkg/logging"
	"github.com/cloud-bulldozer/k8s-netperf/pkg/metrics"
	"gopkg.in/yaml.v3"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// VMExecutor interface for both SSH and virtctl clients
type VMExecutor interface {
	Run(command string) ([]byte, error)
	Close() error
}

// Config describes the netperf tests
type Config struct {
	Parallelism     int    `default:"1" yaml:"parallelism,omitempty"`
	Duration        int    `yaml:"duration,omitempty"`
	Profile         string `yaml:"profile,omitempty"`
	Samples         int    `yaml:"samples,omitempty"`
	MessageSize     int    `yaml:"messagesize,omitempty"`
	MessageReadSize int    `yaml:"messagereadsize,omitempty"`
	Burst           int    `yaml:"burst,omitempty"`
	Service         bool   `default:"false" yaml:"service,omitempty"`
	Metric          string
	AcrossAZ        bool
}

// PerfScenarios describes the different scenarios
type PerfScenarios struct {
	NodeLocal             bool
	AcrossAZ              bool
	HostNetwork           bool
	HostNetworkOnly       bool
	ExternalServer        bool
	Privileged            bool
	Annotations           map[string]string
	Labels                map[string]string
	Configs               []Config
	Pod                   bool
	VM                    bool
	Image                 string
	VMImage               string
	VMHost                string
	VMName                string
	UseVirtctl            bool
	Udn                   bool
	Cudn                  bool
	UdnPluginBinding      string
	BridgeNetwork         string
	BridgeNamespace       string
	BridgeServerNetwork   string
	BridgeClientNetwork   string
	SriovNetwork          string
	MacvlanNetwork        string
	LocalnetNetwork       string
	LocalnetServerNetwork string
	LocalnetClientNetwork string
	IbWriteBwParams       string
	Sockets               uint32
	Cores                 uint32
	Threads               uint32
	Compute               apiv1.ResourceList // --cpu/--memory, request and limit of every benchmark container
	ReadyTimeout          time.Duration      // --ready-timeout, per benchmark Deployment
	RequestedDrivers      []string
	ServerNodeInfo        metrics.NodeInfo
	ClientNodeInfo        metrics.NodeInfo
	Client                apiv1.PodList
	VMClient              apiv1.PodList
	Server                apiv1.PodList
	VMServer              apiv1.PodList
	ClientAcross          apiv1.PodList
	VMClientAcross        apiv1.PodList
	ClientHost            apiv1.PodList
	ServerHost            apiv1.PodList
	NetperfService        *apiv1.Service
	IperfService          *apiv1.Service
	UperfService          *apiv1.Service
	UperfLatService       *apiv1.Service
	NetperfVmService      *apiv1.Service
	IperfVmService        *apiv1.Service
	UperfVmService        *apiv1.Service
	UperfLatVmService     *apiv1.Service
	RestConfig            rest.Config
	ClientSet             *kubernetes.Clientset
	KClient               *kubevirtv1.KubevirtV1Client
	DClient               *dynamic.DynamicClient
	SSHClient             *goph.Client
	VMClientExecutor      VMExecutor
	// CrossCluster places the server side on the cluster of ServerClientSet.
	CrossCluster    bool
	ServerDomain    string
	ServerClientSet *kubernetes.Clientset
}

// struct for bridge options
type BridgeNetworkConfig struct {
	BridgeServerNetwork string `json:"bridgeServerNetwork"`
	BridgeClientNetwork string `json:"bridgeClientNetwork"`
}

type LocalnetNetworkConfig struct {
	LocalnetServerNetwork string `json:"localnetServerNetwork"`
	LocalnetClientNetwork string `json:"localnetClientNetwork"`
}

// Tests we will support in k8s-netperf
const validTests = "tcp_stream_lat|tcp_stream|udp_stream|tcp_rr|udp_rr|tcp_crr|udp_crr|sctp_stream|sctp_rr|sctp_crr"

func validConfig(cfg Config) (bool, error) {
	preEval := regexp.MustCompile("(?i)" + validTests)
	p := preEval.MatchString(cfg.Profile)
	if !p {
		return false, fmt.Errorf("unknown netperf profile")
	}
	if cfg.Duration < 1 {
		return false, fmt.Errorf("duration must be > 0")
	}
	if cfg.Samples < 1 {
		return false, fmt.Errorf("samples must be > 0")
	}
	if cfg.MessageSize < 1 {
		return false, fmt.Errorf("messagesize must be > 0")
	}
	if cfg.Parallelism < 1 {
		return false, fmt.Errorf("parallelism must be > 0")
	}
	return true, nil
}

// ParseConf will read in the netperf configuration file which
// describes which tests to run
// Returns Config struct
func ParseConf(fn string) ([]Config, error) {
	log.Infof("📒 Reading %s file. ", fn)
	buf, err := os.ReadFile(fn)
	if err != nil {
		return nil, err
	}
	c := make(map[string]Config)
	err = yaml.Unmarshal(buf, &c)
	if err != nil {
		return nil, fmt.Errorf("in file %q: %v", fn, err)
	}
	// Ignore the key
	// Pull out the specific tests
	var tests []Config
	for _, value := range c {
		ok, err := validConfig(value)
		if !ok {
			return nil, err
		}
		tests = append(tests, value)
	}
	return tests, nil
}

// ParseV2Conf will read in the netperf configuration file which
// describes which tests to run
// Returns Config struct
func ParseV2Conf(fn string) ([]Config, error) {
	log.Infof("📒 Reading %s file - using ConfigV2 Method. ", fn)
	buf, err := os.ReadFile(fn)
	if err != nil {
		return nil, err
	}
	c := make(map[string][]Config)
	// New YAML structure :
	// tests :
	//   - Test_name :
	//     profile: <xyz> ...
	err = yaml.Unmarshal(buf, &c)
	if err != nil {
		return nil, fmt.Errorf("in file %q: %v", fn, err)
	}

	// Ignore the key
	// Pull out the specific tests
	var tests []Config
	for _, cf := range c {
		for _, cfg := range cf {
			ok, err := validConfig(cfg)
			if !ok {
				return nil, err
			}
			tests = append(tests, cfg)
		}
	}
	return tests, nil
}

// Show Display the netperf config
func Show(c Config, driver string) {
	log.Infof("🗒️  Running %s %s (service %t) for %ds ", driver, c.Profile, c.Service, c.Duration)
}

package k8s

import (
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestCreateDeploymentWorkloadOptions(t *testing.T) {
	testCases := []struct {
		name           string
		annotations    map[string]string
		workloadLabels map[string]string
	}{
		{name: "defaults preserved"},
		{
			name:           "custom annotations and labels",
			annotations:    map[string]string{"example.com/isolation": "enabled"},
			workloadLabels: map[string]string{"example.com/team": "networking"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			params := DeploymentParams{
				Name:           "workload",
				Namespace:      "netperf",
				Replicas:       1,
				Image:          "example.com/image",
				Labels:         map[string]string{"app": "workload"},
				Commands:       [][]string{{"sleep", "3600"}},
				Annotations:    tc.annotations,
				WorkloadLabels: tc.workloadLabels,
			}
			deployment := newDeployment(params)
			if got := deployment.Spec.Template.Annotations["sidecar.istio.io/inject"]; got != "true" {
				t.Errorf("Istio annotation = %q, want true", got)
			}
			if got := deployment.Spec.Template.Annotations["example.com/isolation"]; got != tc.annotations["example.com/isolation"] {
				t.Errorf("custom annotation = %q, want %q", got, tc.annotations["example.com/isolation"])
			}
			if got := deployment.Spec.Template.Labels["example.com/team"]; got != tc.workloadLabels["example.com/team"] {
				t.Errorf("custom label = %q, want %q", got, tc.workloadLabels["example.com/team"])
			}
			if got := deployment.Spec.Template.Labels["app"]; got != "workload" {
				t.Errorf("managed label = %q, want workload", got)
			}
		})
	}
}

func TestNewDeploymentRuntimeClass(t *testing.T) {
	testCases := []struct {
		name             string
		runtimeClass     string
		hostNetwork      bool
		wantRuntimeClass string
	}{
		{name: "defaults preserved"},
		{name: "pod runtime class", runtimeClass: "kata", wantRuntimeClass: "kata"},
		{name: "host network omits runtime class", runtimeClass: "kata", hostNetwork: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			params := DeploymentParams{
				Name:         "workload",
				Namespace:    "netperf",
				Replicas:     1,
				Image:        "example.com/image",
				Labels:       map[string]string{"app": "workload"},
				Commands:     [][]string{{"sleep", "3600"}},
				RuntimeClass: tc.runtimeClass,
				HostNetwork:  tc.hostNetwork,
			}
			deployment := newDeployment(params)
			if tc.wantRuntimeClass == "" {
				if deployment.Spec.Template.Spec.RuntimeClassName != nil {
					t.Errorf("RuntimeClassName = %q, want nil", *deployment.Spec.Template.Spec.RuntimeClassName)
				}
			} else if deployment.Spec.Template.Spec.RuntimeClassName == nil || *deployment.Spec.Template.Spec.RuntimeClassName != tc.wantRuntimeClass {
				t.Errorf("RuntimeClassName = %v, want %q", deployment.Spec.Template.Spec.RuntimeClassName, tc.wantRuntimeClass)
			}
		})
	}
}

func TestNewDeploymentManagedLabelsOverrideCustomLabels(t *testing.T) {
	params := DeploymentParams{
		Name:           "workload",
		Namespace:      "netperf",
		Replicas:       1,
		Image:          "example.com/image",
		Labels:         map[string]string{"role": "server"},
		WorkloadLabels: map[string]string{"role": "client", "example.com/team": "networking"},
		Commands:       [][]string{{"sleep", "3600"}},
	}

	deployment := newDeployment(params)
	if got := deployment.Spec.Selector.MatchLabels["role"]; got != "server" {
		t.Errorf("selector role = %q, want server", got)
	}
	if got := deployment.Spec.Template.Labels["role"]; got != "server" {
		t.Errorf("template role = %q, want server", got)
	}
	if got := deployment.Spec.Template.Labels["example.com/team"]; got != "networking" {
		t.Errorf("custom label = %q, want networking", got)
	}
}

func TestNewDeploymentPreservesGeneratedNetworkAnnotationsWithCustomAnnotations(t *testing.T) {
	params := DeploymentParams{
		Name:               "workload",
		Namespace:          "netperf",
		Replicas:           1,
		Image:              "example.com/image",
		Labels:             map[string]string{"app": "workload"},
		Commands:           [][]string{{"sleep", "3600"}},
		NetworkAnnotations: map[string]string{"k8s.v1.cni.cncf.io/networks": "netperf/benchmark"},
		Annotations: map[string]string{
			"example.com/isolation":       "enabled",
			"sidecar.istio.io/inject":     "false",
			"k8s.v1.cni.cncf.io/networks": "user-network",
		},
	}

	deployment := newDeployment(params)
	annotations := deployment.Spec.Template.Annotations
	if got := annotations["k8s.v1.cni.cncf.io/networks"]; got != "netperf/benchmark" {
		t.Errorf("generated network annotation = %q, want %q", got, "netperf/benchmark")
	}
	if got := annotations["sidecar.istio.io/inject"]; got != "true" {
		t.Errorf("default annotation = %q, want true", got)
	}
	if got := annotations["example.com/isolation"]; got != "enabled" {
		t.Errorf("custom annotation = %q, want enabled", got)
	}
}

func TestDeploymentTemplateMetadataMatches(t *testing.T) {
	existing := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "workload"},
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{"example.com/one": "value"},
					Labels:      map[string]string{"app": "workload", "example.com/team": "networking"},
				},
			},
		},
	}

	testCases := []struct {
		name  string
		dp    DeploymentParams
		match bool
	}{
		{name: "no requested metadata", dp: DeploymentParams{Name: "workload"}, match: true},
		{
			name:  "requested metadata present",
			dp:    DeploymentParams{Name: "workload", Annotations: map[string]string{"example.com/one": "value"}, WorkloadLabels: map[string]string{"example.com/team": "networking"}},
			match: true,
		},
		{
			name: "missing annotation",
			dp:   DeploymentParams{Name: "workload", Annotations: map[string]string{"example.com/two": "value"}},
		},
		{
			name: "annotation value differs",
			dp:   DeploymentParams{Name: "workload", Annotations: map[string]string{"example.com/one": "other"}},
		},
		{
			name: "missing label",
			dp:   DeploymentParams{Name: "workload", WorkloadLabels: map[string]string{"example.com/group": "perf"}},
		},
		{
			name: "label value differs",
			dp:   DeploymentParams{Name: "workload", WorkloadLabels: map[string]string{"example.com/team": "storage"}},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := deploymentTemplateMetadataMatches(existing, tc.dp); got != tc.match {
				t.Errorf("deploymentTemplateMetadataMatches() = %t, want %t", got, tc.match)
			}
		})
	}
}

func TestDeploymentFailureError(t *testing.T) {
	testCases := []struct {
		name       string
		dp         DeploymentParams
		conditions []appsv1.DeploymentCondition
		want       string
	}{
		{
			name: "unavailable runtime class",
			dp:   DeploymentParams{Name: "server", RuntimeClass: "kata"},
			conditions: []appsv1.DeploymentCondition{{
				Type:    appsv1.DeploymentReplicaFailure,
				Status:  corev1.ConditionTrue,
				Reason:  "FailedCreate",
				Message: `pods "server" is forbidden: runtimeclass "kata" not found`,
			}},
			want: `pod workload with runtime class "kata"`,
		},
		{
			name: "unschedulable workload",
			dp:   DeploymentParams{Name: "client"},
			conditions: []appsv1.DeploymentCondition{{
				Type:    appsv1.DeploymentProgressing,
				Status:  corev1.ConditionFalse,
				Reason:  "ProgressDeadlineExceeded",
				Message: "ReplicaSet has timed out progressing.",
			}},
			want: "workload may be unschedulable",
		},
		{
			name: "no failure",
			dp:   DeploymentParams{Name: "server"},
			conditions: []appsv1.DeploymentCondition{{
				Type:   appsv1.DeploymentAvailable,
				Status: corev1.ConditionTrue,
			}},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			d := &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{Name: tc.dp.Name},
				Status:     appsv1.DeploymentStatus{Conditions: tc.conditions},
			}
			err := deploymentFailureError(d, tc.dp)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("deploymentFailureError() error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("deploymentFailureError() error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestWaitForReadyReturnsAlreadyReadyDeployment(t *testing.T) {
	client := fake.NewClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "ready", Namespace: "netperf"},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 1},
	})

	ready, err := WaitForReady(client, DeploymentParams{Name: "ready", Namespace: "netperf"})
	if err != nil {
		t.Fatalf("WaitForReady() error = %v", err)
	}
	if !ready {
		t.Fatal("WaitForReady() = false, want true")
	}
}

func TestDeploymentReadyTimeoutErrorIncludesImageReference(t *testing.T) {
	err := deploymentReadyTimeoutError(DeploymentParams{
		Name:      "server",
		Namespace: "netperf",
		Image:     "mirror.example.local/bench/netperf:v1",
	})
	if got := err.Error(); !strings.Contains(got, "mirror.example.local/bench/netperf:v1") || !strings.Contains(got, "image pull failures") {
		t.Errorf("deploymentReadyTimeoutError() = %q, want image reference and actionable guidance", got)
	}
}

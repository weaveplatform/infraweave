package kube

import (
	"encoding/base64"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

// ExecAPIVersion is the client authentication API a credential plugin
// answers.
const ExecAPIVersion = "client.authentication.k8s.io/v1beta1"

// Cluster is what a cluster stage outputs about its API: where it listens
// and the CA its certificate chains to.
type Cluster struct {
	Endpoint string
	// CACertificate is the CA's PEM certificate.
	CACertificate string
}

// Credential is the plugin kubectl runs for a token on each connection.
// It reads the caller's cloud credentials, so no token is written to
// disk; the cloud's provider names the plugin.
type Credential struct {
	Command string
	Args    []string
	// ProvideClusterInfo hands the plugin the cluster's endpoint and CA.
	ProvideClusterInfo bool
}

// The kubeconfig document WriteKubeconfig writes.
type (
	kubeconfig struct {
		APIVersion     string         `json:"apiVersion"`
		Kind           string         `json:"kind"`
		CurrentContext string         `json:"current-context"` //nolint:tagliatelle // kubeconfig's key
		Clusters       []namedCluster `json:"clusters"`
		Users          []namedUser    `json:"users"`
		Contexts       []namedContext `json:"contexts"`
	}
	namedCluster struct {
		Name    string        `json:"name"`
		Cluster clusterConfig `json:"cluster"`
	}
	clusterConfig struct {
		Server                   string `json:"server"`
		CertificateAuthorityData string `json:"certificate-authority-data"` //nolint:tagliatelle // kubeconfig's key
	}
	namedUser struct {
		Name string `json:"name"`
		User struct {
			Exec execConfig `json:"exec"`
		} `json:"user"`
	}
	execConfig struct {
		Command            string   `json:"command"`
		Args               []string `json:"args"`
		ProvideClusterInfo bool     `json:"provideClusterInfo,omitempty"`
		APIVersion         string   `json:"apiVersion"`
		InteractiveMode    string   `json:"interactiveMode"`
	}
	namedContext struct {
		Name    string `json:"name"`
		Context struct {
			Cluster string `json:"cluster"`
			User    string `json:"user"`
		} `json:"context"`
	}
)

// WriteKubeconfig writes path, readable by its owner alone, as a
// kubeconfig that trusts only c's CA and authenticates through cred,
// which never prompts.
func WriteKubeconfig(path string, c Cluster, cred Credential) error {
	user := namedUser{Name: "lab"}
	user.User.Exec = execConfig{
		Command: cred.Command, Args: cred.Args, ProvideClusterInfo: cred.ProvideClusterInfo,
		APIVersion: ExecAPIVersion, InteractiveMode: "Never",
	}
	if user.User.Exec.Args == nil {
		user.User.Exec.Args = []string{}
	}
	ctx := namedContext{Name: "lab"}
	ctx.Context.Cluster, ctx.Context.User = "lab", "lab"
	doc := kubeconfig{
		APIVersion: "v1", Kind: "Config", CurrentContext: "lab",
		Clusters: []namedCluster{{Name: "lab", Cluster: clusterConfig{
			Server: c.Endpoint, CertificateAuthorityData: base64.StdEncoding.EncodeToString([]byte(c.CACertificate)),
		}}},
		Users:    []namedUser{user},
		Contexts: []namedContext{ctx},
	}
	return journal.WriteJSON(path, doc) //nolint:wrapcheck // WriteJSON names the path
}

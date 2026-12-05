package cloudplatform

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"k8s.io/apimachinery/pkg/util/validation"
)

const inputLimit = 64 << 10

// ErrInputs is returned when a required private cloud input is invalid.
var ErrInputs = errors.New("invalid cloud inputs")

var (
	privateKey  = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
	clusterName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)
	dnsLabel    = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
)

// Variables holds one root's operator-supplied Terraform variables. The
// coordinator can add variables to it without changing their JSON types.
type Variables map[string]json.RawMessage

// Inputs holds the private inputs for one cloud. Platform is set only for
// the cloud hosting the suite's server.
type Inputs struct {
	Identifiers                   map[string]string
	Platform, Cluster, Deployment Variables
	PoolCredentials               map[string]string
	ClusterRequest                ClusterRequest
	Setup                         bool
}

// ClusterRequest identifies the cluster the suite will create or borrow.
type ClusterRequest struct {
	Name       string  `json:"name"`
	Mode       string  `json:"mode"`
	ExistingID *string `json:"existing_id"` //nolint:tagliatelle // Terraform's key
}

type inputDocument struct {
	Cloud struct {
		Provider    string            `json:"provider"`
		Identifiers map[string]string `json:"identifiers"`
	} `json:"cloud"`
	Cluster    Variables       `json:"cluster"`
	Deployment Variables       `json:"deployment"`
	Platform   json.RawMessage `json:"platform"`
	Setup      json.RawMessage `json:"setup"`
}

func readInputs(cloud, path string, identifiers map[string]*regexp.Regexp, host bool, capacity int) (Inputs, error) {
	raw, err := readInputFile(path)
	if err != nil {
		return Inputs{}, err
	}
	if err := checkInputJSON(raw); err != nil {
		return Inputs{}, err
	}
	var doc inputDocument
	if jsonv2.Unmarshal(raw, &doc, jsonv2.RejectUnknownMembers(true)) != nil {
		return Inputs{}, fmt.Errorf("%w: expected one JSON object with cloud, cluster and deployment, and optional platform and setup", ErrInputs)
	}
	return validateInputs(cloud, identifiers, host, capacity, doc)
}

func checkInputJSON(raw []byte) error {
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	for {
		token, err := decoder.ReadToken()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: expected one JSON object", ErrInputs)
		}
		if token.Kind() == jsontext.KindString && privateKey.MatchString(token.String()) {
			return fmt.Errorf("%w: the inputs file carries private key material", ErrInputs)
		}
	}
}

func validateInputs(cloud string, identifiers map[string]*regexp.Regexp, host bool, capacity int, doc inputDocument) (Inputs, error) {
	if doc.Cloud.Provider != cloud {
		return Inputs{}, fmt.Errorf("%w: inputs.cloud.provider must name this cloud", ErrInputs)
	}
	if len(doc.Cloud.Identifiers) != len(identifiers) {
		return Inputs{}, fmt.Errorf("%w: inputs.cloud.identifiers must supply exactly the provider's identifiers", ErrInputs)
	}
	for key, pattern := range identifiers {
		if !pattern.MatchString(doc.Cloud.Identifiers[key]) {
			return Inputs{}, fmt.Errorf("%w: inputs.cloud.identifiers.%s is missing or malformed", ErrInputs, key)
		}
	}
	in := Inputs{Identifiers: doc.Cloud.Identifiers, Cluster: doc.Cluster, Deployment: doc.Deployment}
	if err := variablesAllowed(in.Cluster, "cluster", "ownership", "cloud", "cluster_stage"); err != nil {
		return Inputs{}, err
	}
	if err := variablesAllowed(in.Deployment, "deployment", "ownership", "cloud", "cluster_stage", "server", "module_revision", "artifacts"); err != nil {
		return Inputs{}, err
	}
	if host {
		if err := readPlatform(doc.Platform, &in); err != nil {
			return Inputs{}, err
		}
	}
	if err := readDeployment(&in, capacity, doc.Setup); err != nil {
		return Inputs{}, err
	}
	return in, nil
}

func readInputFile(path string) ([]byte, error) {
	if path == "" {
		return nil, fmt.Errorf("%w: no private inputs file was supplied", ErrInputs)
	}
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("%w: the inputs file needs an absolute path", ErrInputs)
	}
	const requirement = "the inputs file must be a private (0600) regular file of at most 64 KiB"
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > inputLimit {
		return nil, fmt.Errorf("%w: %s", ErrInputs, requirement)
	}
	f, err := os.Open(path) //nolint:gosec // the operator supplies the private file
	if err != nil {
		return nil, fmt.Errorf("%w: the private inputs file is unreadable", ErrInputs)
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%w: %s", ErrInputs, requirement)
	}
	raw, err := io.ReadAll(io.LimitReader(f, inputLimit+1))
	if err != nil || len(raw) > inputLimit {
		return nil, fmt.Errorf("%w: %s", ErrInputs, requirement)
	}
	return raw, nil
}

func readPlatform(raw json.RawMessage, in *Inputs) error {
	if json.Unmarshal(raw, &in.Platform) != nil {
		return fmt.Errorf("%w: inputs.platform must be an object of variables for the host cloud", ErrInputs)
	}
	if old, exists := in.Platform["ingress_cidrs"]; exists {
		var cidrs []string
		if json.Unmarshal(old, &cidrs) != nil || !slices.Contains(cidrs, "0.0.0.0/0") {
			return fmt.Errorf("%w: the provider HTTPS endpoint cannot preserve a restrictive ingress_cidrs allowlist", ErrInputs)
		}
	}
	return variablesAllowed(in.Platform, "platform", "ownership", "operator_keys", "oidc_issuer", "idp", "idp_image", "image")
}

func variablesAllowed(variables Variables, stage string, reserved ...string) error {
	if variables == nil {
		return fmt.Errorf("%w: inputs.%s must be an object of stage variables", ErrInputs, stage)
	}
	for _, name := range reserved {
		if _, ok := variables[name]; ok {
			return fmt.Errorf("%w: inputs.%s may not set coordinator variable %s", ErrInputs, stage, name)
		}
	}
	return nil
}

type poolInput struct {
	Name           string          `json:"resource_name"` //nolint:tagliatelle // Terraform's key
	Mode           string          `json:"mode"`
	Capacity       *int            `json:"capacity"`
	CredentialsRef string          `json:"credentials_ref"` //nolint:tagliatelle // Terraform's key
	PoolID         *string         `json:"pool_id"`         //nolint:tagliatelle // Terraform's key
	Account        json.RawMessage `json:"account"`
	Space          json.RawMessage `json:"space"`
}

func readDeployment(in *Inputs, capacity int, setup json.RawMessage) error {
	if json.Unmarshal(in.Deployment["cluster"], &in.ClusterRequest) != nil || !clusterName.MatchString(in.ClusterRequest.Name) {
		return fmt.Errorf("%w: inputs.deployment.cluster needs a valid name", ErrInputs)
	}
	cluster := in.ClusterRequest
	switch cluster.Mode {
	case "create":
		if cluster.ExistingID != nil {
			return fmt.Errorf("%w: inputs.deployment.cluster.existing_id is only for existing mode", ErrInputs)
		}
	case "existing":
		if cluster.ExistingID == nil || *cluster.ExistingID == "" {
			return fmt.Errorf("%w: inputs.deployment.cluster.existing_id is required for existing mode", ErrInputs)
		}
	default:
		return fmt.Errorf("%w: inputs.deployment.cluster.mode must be create or existing", ErrInputs)
	}
	var pools []poolInput
	if json.Unmarshal(in.Deployment["pools"], &pools) != nil || len(pools) == 0 {
		return fmt.Errorf("%w: inputs.deployment.pools must list pools with explicit capacity", ErrInputs)
	}
	if err := validatePools(pools, capacity); err != nil {
		return err
	}
	_, controller, err := workerReferences(in.Deployment, pools)
	if err != nil {
		return err
	}
	if setup != nil {
		return readSetup(in, setup, pools, controller)
	}
	return nil
}

func validatePools(pools []poolInput, capacity int) error {
	names := make(map[string]bool, len(pools))
	for _, p := range pools {
		if len(validation.IsDNS1123Subdomain(p.Name)) != 0 || names[p.Name] {
			return fmt.Errorf("%w: inputs.deployment.pools needs distinct Kubernetes resource names", ErrInputs)
		}
		names[p.Name] = true
		if len(validation.IsDNS1123Subdomain(p.CredentialsRef)) != 0 {
			return fmt.Errorf("%w: a pool's credentials_ref must be a valid Secret name", ErrInputs)
		}
		if p.Capacity == nil || *p.Capacity < 0 {
			return fmt.Errorf("%w: inputs.deployment.pools must list pools with explicit capacity", ErrInputs)
		}
		if *p.Capacity > capacity {
			return fmt.Errorf("%w: requested pool capacity exceeds the suite bound", ErrInputs)
		}
		capacity -= *p.Capacity
		switch p.Mode {
		case "Managed":
			if p.PoolID != nil || p.Account != nil || p.Space != nil {
				return fmt.Errorf("%w: a Managed pool may not set account, space or pool_id", ErrInputs)
			}
		case "Existing", "Public":
			if p.PoolID == nil || *p.PoolID == "" {
				return fmt.Errorf("%w: an Existing or Public pool requires pool_id", ErrInputs)
			}
			if p.Mode == "Public" && (p.Account != nil && string(p.Account) != "null" || p.Space != nil && string(p.Space) != "null") {
				return fmt.Errorf("%w: a Public pool may not set account or space", ErrInputs)
			}
		default:
			return fmt.Errorf("%w: pool mode must be Managed, Existing or Public", ErrInputs)
		}
	}
	return nil
}

func readSetup(in *Inputs, raw json.RawMessage, pools []poolInput, controller *controllerReference) error {
	var setup *struct {
		PoolCredentials map[string]string `json:"pool_credentials"` //nolint:tagliatelle // cloud input key
	}
	if jsonv2.Unmarshal(raw, &setup, jsonv2.RejectUnknownMembers(true)) != nil || setup == nil {
		return fmt.Errorf("%w: inputs.setup takes only pool_credentials", ErrInputs)
	}
	borrowed := make(map[string]bool)
	for _, p := range pools {
		if p.Mode != "Managed" {
			borrowed[p.Name] = true
		}
	}
	if len(borrowed) != len(setup.PoolCredentials) {
		return fmt.Errorf("%w: inputs.setup.pool_credentials must name exactly the Existing and Public pools", ErrInputs)
	}
	for name, path := range setup.PoolCredentials {
		if !borrowed[name] {
			return fmt.Errorf("%w: inputs.setup.pool_credentials must name exactly the Existing and Public pools", ErrInputs)
		}
		if _, err := delegatedPoolCredentials(path); err != nil {
			return err
		}
	}
	if err := checkSetupSecretNames(controller, pools); err != nil {
		return err
	}
	in.PoolCredentials = setup.PoolCredentials
	in.Setup = true
	return nil
}

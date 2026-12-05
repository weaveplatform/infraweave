package cloudplatform

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/weaveplatform/infraweave/test/lab/evidence"
)

var secretDataKey = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,253}$`)

type namespaceInput struct {
	Name  string `json:"name"`
	Owned *bool  `json:"setup_owned"` //nolint:tagliatelle // Terraform's key
}

type controllerReference struct {
	Name      string `json:"name"`
	IDKey     string `json:"id_key"`     //nolint:tagliatelle // Terraform's key
	SecretKey string `json:"secret_key"` //nolint:tagliatelle // Terraform's key
}

type kubeSecret struct {
	Name string
	Data map[string][]byte
}

func workerSecrets(in Inputs, controllerFile string) (namespaceInput, []kubeSecret, error) {
	var pools []poolInput
	if json.Unmarshal(in.Deployment["pools"], &pools) != nil || len(pools) == 0 {
		return namespaceInput{}, nil, fmt.Errorf("%w: setup needs the deployment's pools", ErrInputs)
	}
	ns, ref, err := workerReferences(in.Deployment, pools)
	if err != nil {
		return ns, nil, err
	}
	if err := checkSetupSecretNames(ref, pools); err != nil {
		return ns, nil, err
	}
	secrets := make([]kubeSecret, 0, len(pools)+1)
	if ref != nil {
		secret, err := controllerSecret(*ref, controllerFile)
		if err != nil {
			return ns, nil, err
		}
		secrets = append(secrets, secret)
	}
	for _, pool := range pools {
		secret, err := poolSecret(pool, in.PoolCredentials[pool.Name])
		if err != nil {
			return ns, nil, err
		}
		secrets = append(secrets, secret)
	}
	return ns, secrets, nil
}

func workerReferences(deployment Variables, pools []poolInput) (namespaceInput, *controllerReference, error) {
	ns, err := readWorkerNamespace(deployment["namespace"])
	if err != nil {
		return ns, nil, err
	}
	var ref *controllerReference
	if raw := deployment["management_credentials_ref"]; raw != nil && json.Unmarshal(raw, &ref) != nil {
		return ns, nil, fmt.Errorf("%w: invalid worker controller Secret reference", ErrInputs)
	}
	if (ref != nil) != slices.ContainsFunc(pools, func(p poolInput) bool { return p.Mode == "Managed" }) {
		return ns, nil, fmt.Errorf("%w: a controller Secret is required only for managed pools", ErrInputs)
	}
	if ref != nil && (len(validation.IsDNS1123Subdomain(ref.Name)) != 0 || !secretDataKey.MatchString(ref.IDKey) ||
		!secretDataKey.MatchString(ref.SecretKey) || ref.IDKey == ref.SecretKey) {
		return ns, nil, fmt.Errorf("%w: invalid worker controller Secret name or field", ErrInputs)
	}
	return ns, ref, nil
}

func readWorkerNamespace(raw json.RawMessage) (namespaceInput, error) {
	var ns namespaceInput
	if json.Unmarshal(raw, &ns) != nil || ns.Owned == nil || !workerNamespace(ns.Name) {
		return ns, fmt.Errorf("%w: inputs.deployment.namespace needs a name and setup_owned", ErrInputs)
	}
	return ns, nil
}

func checkSetupSecretNames(ref *controllerReference, pools []poolInput) error {
	names := make(map[string]bool, len(pools)+1)
	if ref != nil {
		if !dnsLabel.MatchString(ref.Name) {
			return fmt.Errorf("%w: setup needs a controller Secret name that is a DNS label", ErrInputs)
		}
		names[ref.Name] = true
	}
	for _, pool := range pools {
		if !dnsLabel.MatchString(pool.CredentialsRef) || names[pool.CredentialsRef] {
			return fmt.Errorf("%w: setup needs distinct and valid Secret names", ErrInputs)
		}
		names[pool.CredentialsRef] = true
	}
	return nil
}

func workerNamespace(name string) bool {
	return dnsLabel.MatchString(name) && name != "default" && !strings.HasPrefix(name, "kube-")
}

func controllerSecret(ref controllerReference, path string) (kubeSecret, error) {
	data, err := privatePair(path, "the onboarded worker controller key", "id", "secret")
	if err != nil {
		return kubeSecret{}, err
	}
	return kubeSecret{Name: ref.Name, Data: map[string][]byte{ref.IDKey: []byte(data["id"]), ref.SecretKey: []byte(data["secret"])}}, nil
}

func poolSecret(pool poolInput, path string) (kubeSecret, error) {
	result := kubeSecret{Name: pool.CredentialsRef}
	switch pool.Mode {
	case "Managed":
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return result, fmt.Errorf("generate managed pool key: %w", err)
		}
		raw, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			return result, fmt.Errorf("encode managed pool key: %w", err)
		}
		result.Data = map[string][]byte{"privateKey": pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: raw})}
	case "Existing", "Public":
		data, err := delegatedPoolCredentials(path)
		if err != nil {
			return result, err
		}
		result.Data = map[string][]byte{"token": []byte(data["token"]), "privateKey": []byte(data["privateKey"])}
	default:
		return result, fmt.Errorf("%w: unknown pool mode", ErrInputs)
	}
	return result, nil
}

func delegatedPoolCredentials(path string) (map[string]string, error) {
	return privatePair(path, "the delegated pool credentials", "token", "privateKey")
}

func privatePair(path, what, first, second string) (map[string]string, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("%w: %s needs an absolute private file path", ErrInputs, what)
	}
	data, err := evidence.ReadPrivate(path, what)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInputs, err)
	}
	if len(data) != 2 || data[first] == "" || data[second] == "" {
		return nil, fmt.Errorf("%w: %s must contain exactly %s and %s", ErrInputs, what, first, second)
	}
	return data, nil
}

package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

// ErrOwnership describes a Kubernetes object whose identity or owner differs
// from the run's record.
var ErrOwnership = errors.New("Kubernetes object ownership could not be verified") //nolint:staticcheck,revive // Kubernetes is a proper noun

// ErrObjectMissing is a confirmed absence of the named object.
var ErrObjectMissing = errors.New("object is absent")

// Object identifies a namespace or, when Namespace is set, a Secret.
type Object struct{ Namespace, Name string }

// ObjectMetadata is the identity and owner needed to manage an object.
type ObjectMetadata struct {
	Name            string            `json:"name"`
	Namespace       string            `json:"namespace"`
	UID             string            `json:"uid"`
	ResourceVersion string            `json:"resourceVersion"`
	Labels          map[string]string `json:"labels"`
}

const metadataOutput = `jsonpath-as-json={.metadata}`

// Metadata reads only an object's metadata from kubectl's output. A confirmed
// NotFound returns ErrObjectMissing.
func (k *Kubectl) Metadata(ctx context.Context, object Object) (*ObjectMetadata, error) {
	args := make([]string, 0, 8)
	if object.Namespace != "" {
		args = append(args, "get", "secret", object.Name, "--namespace", object.Namespace)
	} else {
		args = append(args, "get", "namespace", object.Name)
	}
	args = append(args, "--ignore-not-found", "-o", metadataOutput)
	out, err := k.Run(ctx, args...)
	if err != nil {
		return nil, err
	}
	if out.Failed() {
		return nil, fmt.Errorf("%w: read Kubernetes metadata", ErrOwnership)
	}
	return metadata(out.Stdout, object)
}

// Create creates a new object and returns its metadata. It never replaces an
// existing object. Secret data goes on stdin, and any refusal is withheld.
func (k *Kubectl) Create(ctx context.Context, object Object, document any) (*ObjectMetadata, error) {
	raw, err := json.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("%w: encode Kubernetes object", ErrOwnership)
	}
	out, err := k.run(ctx, Timeout, raw, []string{"create", "--field-manager=" + FieldManager, "-f", "-", "-o", metadataOutput})
	if err != nil {
		return nil, err
	}
	if out.Failed() {
		return nil, fmt.Errorf("%w: create Kubernetes object", ErrOwnership)
	}
	value, err := metadata(out.Stdout, object)
	if err != nil || value == nil {
		return nil, fmt.Errorf("%w: create returned no matching metadata", ErrOwnership)
	}
	return value, nil
}

func metadata(output string, object Object) (*ObjectMetadata, error) {
	output = strings.TrimSpace(output)
	if output == "" {
		return nil, ErrObjectMissing
	}
	var values []ObjectMetadata
	if json.Unmarshal([]byte(output), &values) == nil && values != nil {
		if len(values) == 0 {
			return nil, ErrObjectMissing
		}
		if len(values) == 1 {
			value := &values[0]
			if value.Name == object.Name && value.Namespace == object.Namespace && value.UID != "" && value.ResourceVersion != "" {
				return value, nil
			}
		}
	}
	return nil, fmt.Errorf("%w: metadata does not identify the expected object", ErrOwnership)
}

// CheckOwner requires the owner label and, when known, the recorded UID.
func (m *ObjectMetadata) CheckOwner(owner, uid string) error {
	if m.Labels[journal.OwnerLabel] != owner || uid != "" && m.UID != uid {
		return fmt.Errorf("%w: owner label or recorded UID differs", ErrOwnership)
	}
	return nil
}

// DeleteOwned deletes exactly the object at the version it reads, then
// verifies absence. This prevents deleting a replacement at the same name.
func (k *Kubectl) DeleteOwned(ctx context.Context, object Object, owner, uid string, bound time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	return k.deleteOwned(ctx, object, owner, uid, nil)
}

func (k *Kubectl) deleteOwned(ctx context.Context, object Object, owner, uid string, waiting func(context.Context)) error {
	current, err := k.Metadata(ctx, object)
	if errors.Is(err, ErrObjectMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := current.CheckOwner(owner, uid); err != nil {
		return err
	}
	if err := k.deleteVersion(ctx, object, current); err != nil {
		return err
	}
	return k.waitForAbsence(ctx, object, owner, current.UID, waiting)
}

func (k *Kubectl) deleteVersion(ctx context.Context, object Object, current *ObjectMetadata) error {
	uri := "/api/v1/namespaces/" + url.PathEscape(object.Name)
	if object.Namespace != "" {
		uri = "/api/v1/namespaces/" + url.PathEscape(object.Namespace) + "/secrets/" + url.PathEscape(object.Name)
	}
	// ref: https://kubernetes.io/docs/reference/kubernetes-api/definitions/delete-options-v1-meta/
	options := map[string]any{"apiVersion": "v1", "kind": "DeleteOptions", "preconditions": map[string]string{
		"uid": current.UID, "resourceVersion": current.ResourceVersion,
	}}
	raw, err := json.Marshal(options)
	if err != nil {
		return fmt.Errorf("encode Kubernetes delete preconditions: %w", err)
	}
	out, err := k.run(ctx, Timeout, raw, []string{"delete", "--raw", uri, "-f", "-"})
	if err != nil {
		return err
	}
	if out.Failed() {
		if _, err := k.Metadata(ctx, object); !errors.Is(err, ErrObjectMissing) {
			return fmt.Errorf("%w: Kubernetes delete was refused", ErrOwnership)
		}
	}
	return nil
}

func (k *Kubectl) waitForAbsence(ctx context.Context, object Object, owner, uid string, waiting func(context.Context)) error {
	for {
		current, err := k.Metadata(ctx, object)
		if errors.Is(err, ErrObjectMissing) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := current.CheckOwner(owner, uid); err != nil {
			return err
		}
		if waiting != nil {
			waiting(ctx)
		}
		if err := sleep(ctx, NamespacePoll); err != nil {
			return fmt.Errorf("wait for Kubernetes object deletion: %w", err)
		}
	}
}

// WaitAPI waits for the authenticated cluster readiness endpoint, using the
// CA and exec credential plugin in this client's kubeconfig.
func (k *Kubectl) WaitAPI(ctx context.Context, bound time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	for {
		out, err := k.Run(ctx, "get", "--raw", "/readyz")
		if err == nil && !out.Failed() && strings.TrimSpace(out.Stdout) == "ok" {
			return nil
		}
		var unavailable *UnavailableError
		if errors.As(err, &unavailable) && unavailable.Reason == "kubectl is not installed" {
			return err
		}
		if err := sleep(ctx, NamespacePoll); err != nil {
			return fmt.Errorf("cluster API readiness was not verified: %w", err)
		}
	}
}

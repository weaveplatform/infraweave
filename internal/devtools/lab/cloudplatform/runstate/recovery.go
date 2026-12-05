package runstate

import (
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
)

// The journal and each root's input document are separate, bounded objects.
const recoveryLimit = 8 << 20

const hostCredentialFile = "operator-recovery.json"

// ErrRecovery is returned for an invalid or unreadable recovery object.
var ErrRecovery = errors.New("invalid cloud run recovery object")

// PutJournal checkpoints a deployment journal. An empty tag creates the
// initial journal. Subsequent writes must supply the version read or saved.
func (r Run) PutJournal(ctx context.Context, value *journal.Deployment, tag string) (string, error) {
	if !r.validJournal(value) {
		return "", fmt.Errorf("%w: the journal does not identify this run", ErrRecovery)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("%w: the deployment journal cannot be encoded", ErrRecovery)
	}
	return r.store.put(ctx, r.prefix()+journal.File, raw, tag)
}

// LoadJournal returns the saved journal and the tag needed to update it.
func (r Run) LoadJournal(ctx context.Context) (*journal.Deployment, string, error) {
	key := r.prefix() + journal.File
	raw, tag, err := r.store.get(ctx, key)
	if err != nil {
		// A state role scoped by list prefix may receive AccessDenied on a
		// missing object. Its authenticated list can still prove absence.
		if errors.Is(err, ErrRecovery) {
			if objects, listErr := r.store.list(ctx, r.prefix()); listErr == nil && objects[key] == "" {
				return nil, "", ErrMissing
			}
		}
		return nil, "", err
	}
	var value journal.Deployment
	if jsonv2.Unmarshal(raw, &value, jsonv2.RejectUnknownMembers(true)) != nil || !r.validJournal(&value) {
		return nil, "", fmt.Errorf("%w: the journal does not identify this run", ErrRecovery)
	}
	return &value, tag, nil
}

func (r Run) validJournal(j *journal.Deployment) bool {
	return j != nil && j.Owner == r.owner && j.Schema == journal.Schema &&
		(j.Kind == journal.KindManagedCloudWorkers || j.Kind == journal.KindCloudFixture)
}

// PutInputs saves the exact variables used to plan a stage before apply
// can start. The private object is created once and kept apart from evidence
// and the deployment journal.
func (r Root) PutInputs(ctx context.Context, raw []byte) error {
	if err := r.checkInputs(raw); err != nil {
		return err
	}
	_, err := r.run.store.put(ctx, r.prefix+terraform.VariablesFile, raw, "")
	return err
}

// LoadInputs restores the variables used to destroy a stage on a new runner.
func (r Root) LoadInputs(ctx context.Context) ([]byte, error) {
	raw, _, err := r.run.store.get(ctx, r.prefix+terraform.VariablesFile)
	if err != nil {
		return nil, err
	}
	if err := r.checkInputs(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// HostCredential authorizes cleanup of the lab tenants on the run's
// dedicated platform after the original runner is lost.
type HostCredential struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

// PutHostCredential writes the host's recovery credential before apply.
// It is kept out of the deployment journal and redacted evidence.
func (r Root) PutHostCredential(ctx context.Context, value HostCredential) error {
	if r.name != "platform" || value.ID == "" || value.Secret == "" {
		return fmt.Errorf("%w: a host credential needs a platform stage, id and secret", ErrRecovery)
	}
	raw, err := json.Marshal(value) //nolint:gosec // written only to the run's encrypted, private recovery object
	if err != nil {
		return fmt.Errorf("%w: the host credential cannot be encoded", ErrRecovery)
	}
	_, err = r.run.store.put(ctx, r.prefix+hostCredentialFile, raw, "")
	return err
}

// LoadHostCredential restores the platform operator's credential.
func (r Root) LoadHostCredential(ctx context.Context) (HostCredential, error) {
	var value HostCredential
	if r.name != "platform" {
		return value, fmt.Errorf("%w: a host credential needs a platform stage", ErrRecovery)
	}
	raw, _, err := r.run.store.get(ctx, r.prefix+hostCredentialFile)
	if err != nil {
		return value, err
	}
	if jsonv2.Unmarshal(raw, &value, jsonv2.RejectUnknownMembers(true)) != nil || value.ID == "" || value.Secret == "" {
		return HostCredential{}, fmt.Errorf("%w: the host credential cannot be decoded", ErrRecovery)
	}
	return value, nil
}

func (r Root) checkInputs(raw []byte) error {
	var value map[string]json.RawMessage
	if len(raw) > recoveryLimit || jsonv2.Unmarshal(raw, &value) != nil || value == nil {
		return fmt.Errorf("%w: Terraform variables must be a bounded JSON object", ErrRecovery)
	}
	if err := terraform.CheckVariablesOwner(raw, r.run.owner); err != nil {
		return fmt.Errorf("%w: Terraform variables do not identify this run", ErrRecovery)
	}
	return nil
}

func (s Store) put(ctx context.Context, key string, raw []byte, tag string) (string, error) {
	if len(raw) > recoveryLimit {
		return "", fmt.Errorf("%w: recovery object exceeds its size limit", ErrRecovery)
	}
	if tag == "*" {
		return "", fmt.Errorf("%w: a recovery update needs an exact object tag", ErrRecovery)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	in := &s3.PutObjectInput{
		Bucket: aws.String(s.settings.Bucket), Key: aws.String(key), Body: bytes.NewReader(raw),
		ContentType: aws.String("application/json"), ServerSideEncryption: types.ServerSideEncryptionAes256,
	}
	if tag == "" {
		in.IfNoneMatch = aws.String("*")
	} else {
		in.IfMatch = aws.String(tag)
	}
	out, err := s.client.PutObject(ctx, in)
	if err != nil {
		return "", stateError(ctx, "write", err)
	}
	if out == nil || aws.ToString(out.ETag) == "" || *out.ETag == "*" {
		return "", fmt.Errorf("%w: write did not return an exact object tag", ErrRecovery)
	}
	return *out.ETag, nil
}

func (s Store) get(ctx context.Context, key string) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.settings.Bucket), Key: aws.String(key)})
	if err != nil {
		return nil, "", stateError(ctx, "read", err)
	}
	if out == nil || out.Body == nil {
		return nil, "", fmt.Errorf("%w: read returned no object", ErrRecovery)
	}
	defer func() { _ = out.Body.Close() }()
	if tag := aws.ToString(out.ETag); tag == "" || tag == "*" || out.ServerSideEncryption != types.ServerSideEncryptionAes256 {
		return nil, "", fmt.Errorf("%w: the object needs an S3 tag and server-side encryption", ErrRecovery)
	}
	raw, err := io.ReadAll(io.LimitReader(out.Body, recoveryLimit+1))
	if err != nil || len(raw) > recoveryLimit {
		return nil, "", fmt.Errorf("%w: recovery object is unreadable or exceeds its size limit", ErrRecovery)
	}
	return raw, *out.ETag, nil
}

func stateError(ctx context.Context, operation string, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%s cloud run state: %w", operation, context.Cause(ctx))
	}
	var api smithy.APIError
	if errors.As(err, &api) {
		switch api.ErrorCode() {
		case "NoSuchKey", "NotFound":
			return fmt.Errorf("%s: %w", operation, ErrMissing)
		case "PreconditionFailed", "ConditionalRequestConflict":
			return fmt.Errorf("%s: %w", operation, ErrChanged)
		}
	}
	return fmt.Errorf("%w: could not %s from the state bucket", ErrRecovery, operation)
}

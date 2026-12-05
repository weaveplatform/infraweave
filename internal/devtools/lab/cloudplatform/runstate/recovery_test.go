package runstate

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

func TestUnitRecoveryRequiresEncryptedAndCompleteInputs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(*s3.GetObjectOutput)
	}{
		{"missing body", func(out *s3.GetObjectOutput) { out.Body = nil }},
		{"unencrypted object", func(out *s3.GetObjectOutput) { out.ServerSideEncryption = "" }},
		{"missing object tag", func(out *s3.GetObjectOutput) { out.ETag = nil }},
		{"unreadable body", func(out *s3.GetObjectOutput) { out.Body = io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF)) }},
		{"oversized body", func(out *s3.GetObjectOutput) {
			out.Body = io.NopCloser(strings.NewReader(strings.Repeat("a", recoveryLimit+1)))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, run, client := fixture(t)
			root, err := run.Root("aws", "cluster")
			if err != nil {
				t.Fatal(err)
			}
			if raw, err := root.LoadInputs(t.Context()); raw != nil || !errors.Is(err, ErrMissing) {
				t.Fatalf("missing inputs = %v", err)
			}
			out := &s3.GetObjectOutput{
				ETag: aws.String(`"source"`), ServerSideEncryption: types.ServerSideEncryptionAes256,
				Body: io.NopCloser(strings.NewReader(`{"owner":"` + run.owner + `"}`)),
			}
			tc.change(out)
			client.getOverride = out
			if raw, err := root.LoadInputs(t.Context()); raw != nil || !errors.Is(err, ErrRecovery) {
				t.Fatalf("invalid response supplied recovery inputs: %v", err)
			}
		})
	}
}

func TestUnitRecoveryRefusesInvalidHostCredentialsAndVariables(t *testing.T) {
	t.Parallel()
	_, run, client := fixture(t)
	cluster, err := run.Root("aws", "cluster")
	if err != nil {
		t.Fatal(err)
	}
	platform, err := run.Root("aws", "platform")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cluster.LoadHostCredential(t.Context()); !errors.Is(err, ErrRecovery) {
		t.Fatalf("cluster accepted a host credential: %v", err)
	}
	if err := platform.PutHostCredential(t.Context(), HostCredential{ID: "fixture"}); !errors.Is(err, ErrRecovery) {
		t.Fatalf("stored an incomplete credential: %v", err)
	}
	if _, err := platform.LoadHostCredential(t.Context()); !errors.Is(err, ErrMissing) {
		t.Fatalf("missing platform credential: %v", err)
	}
	client.values[platform.prefix+hostCredentialFile] = object{raw: []byte(`{"id":"fixture"}`), tag: `"credential"`}
	if value, err := platform.LoadHostCredential(t.Context()); value != (HostCredential{}) || !errors.Is(err, ErrRecovery) {
		t.Fatalf("returned an incomplete platform credential: %v", err)
	}
	writes := client.writes
	for _, raw := range []string{`null`, `[]`, `{"owner":}`} {
		if err := cluster.PutInputs(t.Context(), []byte(raw)); !errors.Is(err, ErrRecovery) || client.writes != writes {
			t.Fatalf("stored invalid Terraform variables: %v", err)
		}
	}
}

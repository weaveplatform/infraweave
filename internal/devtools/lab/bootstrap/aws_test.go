package bootstrap_test

import (
	"net/http"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/bootstrap"
)

func TestUnitTheAWSBackendReadsTheCallerBucketAndObjectsAsTheProfile(t *testing.T) {
	f, url := newAWSFake(t)
	o := awsFiles(t)
	o.Endpoint = url
	b, err := bootstrap.NewAWS(t.Context(), bootstrap.State{Bucket: stateBucket, Region: "eu-north-1", Profile: "infraweave-lab"}, o)
	if err != nil {
		t.Fatal(err)
	}
	if arn, err := b.Caller(t.Context()); err != nil || arn != operatorARN {
		t.Errorf("Caller = %q, %v", arn, err)
	}
	if err := b.Bucket(t.Context()); err != nil {
		t.Errorf("Bucket = %v", err)
	}
	if ok, err := b.Object(t.Context(), "base/aws/terraform.tfstate"); err != nil || !ok {
		t.Errorf("Object of a state = %v, %v", ok, err)
	}
	if ok, err := b.Object(t.Context(), "none/aws/terraform.tfstate"); err != nil || ok {
		t.Errorf("Object of no state = %v, %v", ok, err)
	}
	f.bucket = http.StatusForbidden
	if err := b.Bucket(t.Context()); err == nil {
		t.Error("Bucket of a forbidden bucket passed")
	}
	if _, err := b.Object(t.Context(), "none/aws/terraform.tfstate"); err == nil {
		t.Error("Object of a forbidden bucket passed")
	}
	o.Endpoint = "http://127.0.0.1:1"
	b, err = bootstrap.NewAWS(t.Context(), bootstrap.State{Bucket: stateBucket, Region: "eu-north-1", Profile: "infraweave-lab"}, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Caller(t.Context()); err == nil {
		t.Error("Caller without STS passed")
	}
}

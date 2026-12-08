package config_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/agent/config"
)

const gcpRole = "arn:aws:iam::333333333333:role/gcp-workers"

func TestUnitLoadCloud(t *testing.T) {
	// The environment overrides the file's identity, and the file names
	// the role.
	f := file(t, "launcher:\n  cloud:\n    aws:\n      identity: default\n      role_arn: "+gcpRole+"\n")
	t.Setenv("INFRAWEAVE_LAUNCHER_CLOUD_AWS_IDENTITY", "gcp")
	c, err := load(t, "--config", f)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Launcher.Cloud.AWS; got.Identity != config.AWSIdentityGCP || got.RoleARN != gcpRole {
		t.Fatalf("cloud.aws = %+v", got)
	}
	// An unknown key under cloud.aws fails the start.
	t.Setenv("INFRAWEAVE_LAUNCHER_CLOUD_AWS_IDENTITY", "")
	if _, err := load(t, "--config", file(t, "launcher:\n  cloud:\n    aws:\n      access_key: x\n")); err == nil ||
		!strings.Contains(err.Error(), "invalid keys") {
		t.Fatalf("an unknown key: %v", err)
	}
	t.Setenv("INFRAWEAVE_LAUNCHER_CLOUD_AWS_IDENTITY", "aws")
	if _, err := load(t); !errors.Is(err, config.ErrConfig) || !strings.Contains(err.Error(), "launcher.cloud.aws.identity") {
		t.Fatalf("an unknown identity: %v", err)
	}
}

func TestUnitCloudAWSValidate(t *testing.T) {
	for _, c := range []struct {
		aws config.CloudAWS
		ok  bool
	}{
		{config.CloudAWS{}, true},
		{config.CloudAWS{Identity: config.AWSIdentityDefault}, true},
		{config.CloudAWS{Identity: config.AWSIdentityGCP, RoleARN: gcpRole}, true},
		{config.CloudAWS{Identity: config.AWSIdentityGCP}, false},
		{config.CloudAWS{Identity: config.AWSIdentityGCP, RoleARN: "arn:aws:iam::333333333333:user/x"}, false},
		{config.CloudAWS{RoleARN: gcpRole}, false},
		{config.CloudAWS{Identity: "GCP", RoleARN: gcpRole}, false},
		{config.CloudAWS{Identity: config.AWSIdentityAzure, RoleARN: gcpRole, Audience: "api://infraweave-aws"}, true},
		{config.CloudAWS{Identity: config.AWSIdentityAzure, RoleARN: gcpRole}, false},
		{config.CloudAWS{Identity: config.AWSIdentityAzure, Audience: "api://infraweave-aws"}, false},
		{config.CloudAWS{Identity: config.AWSIdentityGCP, RoleARN: gcpRole, Audience: "api://infraweave-aws"}, false},
	} {
		err := c.aws.Validate("x.cloud.aws")
		if (err == nil) != c.ok || err != nil && (!errors.Is(err, config.ErrConfig) || !strings.Contains(err.Error(), ": x.cloud.aws.")) {
			t.Errorf("%+v: %v", c.aws, err)
		}
	}
}

func TestUnitLoadCloudGCPEndpoints(t *testing.T) {
	t.Setenv("INFRAWEAVE_LAUNCHER_CLOUD_GCP_STS_ENDPOINT", "https://sts.example")
	c, err := load(t, "--config", file(t, "launcher:\n  cloud:\n    gcp:\n      iamcredentials_endpoint: https://iam.example/\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Launcher.Cloud.GCP; got.STSEndpoint != "https://sts.example" || got.IAMCredentialsEndpoint != "https://iam.example/" {
		t.Fatalf("cloud.gcp = %+v", got)
	}
	t.Setenv("INFRAWEAVE_LAUNCHER_CLOUD_GCP_STS_ENDPOINT", "http://sts.example")
	if _, err := load(t); !errors.Is(err, config.ErrConfig) || !strings.Contains(err.Error(), "launcher.cloud.gcp.sts_endpoint") {
		t.Fatalf("an http endpoint: %v", err)
	}
}

func TestUnitCloudGCPValidate(t *testing.T) {
	for _, c := range []struct {
		gcp config.CloudGCP
		ok  bool
	}{
		{config.CloudGCP{}, true},
		{config.CloudGCP{STSEndpoint: "https://sts.example", IAMCredentialsEndpoint: "https://iam.example:8443/base"}, true},
		{config.CloudGCP{STSEndpoint: "http://sts.example"}, false},
		{config.CloudGCP{IAMCredentialsEndpoint: "https://"}, false},
		{config.CloudGCP{IAMCredentialsEndpoint: "sts.example"}, false},
		{config.CloudGCP{STSEndpoint: "https://%zz"}, false},
	} {
		err := c.gcp.Validate("x.cloud.gcp")
		if (err == nil) != c.ok || err != nil && (!errors.Is(err, config.ErrConfig) || !strings.Contains(err.Error(), ": x.cloud.gcp.")) {
			t.Errorf("%+v: %v", c.gcp, err)
		}
	}
}

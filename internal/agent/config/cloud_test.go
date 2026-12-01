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

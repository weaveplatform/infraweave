package scenario

import (
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/test/lab/suite"
)

func TestUnitFixtureChecksRequireEveryExpectedPackageAndTest(t *testing.T) {
	t.Parallel()
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	selected, err := catalog.Suite("kek-cloud")
	if err != nil {
		t.Fatal(err)
	}
	checks := selected.Checks["google"]
	const passKEK = `{"Action":"pass","Package":"` + Module + `/internal/platform/crypt/kek/gcpkms","Test":"TestE2EGCPKMSLive"}` + "\n"
	const passSigner = `{"Action":"pass","Package":"` + Module + `/internal/platform/crypt/signer/gcpkms","Test":"TestE2EGCPKMSLive"}` + "\n"
	if err := verifyCloudChecks(checks, []byte(passKEK)); !errors.Is(err, ErrFailed) {
		t.Fatalf("missing signer report: %v", err)
	}
	if err := verifyCloudChecks(checks, []byte(passKEK+passSigner)); err != nil {
		t.Fatal(err)
	}
}

func TestUnitFixtureCheckUsesTheSelectedProfileAndFixture(t *testing.T) {
	t.Parallel()
	env := fixtureEnvironment([]string{
		"AWS_ACCESS_KEY_ID=provisioner", "AWS_PROFILE=old", "AWS_CONFIG_FILE=/config",
		"INFRAWEAVE_TEST_S3_BUCKET=standing-bucket", "AZURE_CLIENT_ID=another-principal",
	}, "aws", "writer", "fixture-writer", map[string]string{"INFRAWEAVE_TEST_S3_BUCKET": "run-bucket"})
	for _, want := range []string{
		"AWS_PROFILE=fixture-writer", "AWS_CONFIG_FILE=/config", "INFRAWEAVE_TEST_S3_BUCKET=run-bucket", "INFRAWEAVE_TEST_CLOUD_IDENTITY=writer",
	} {
		if !slices.Contains(env, want) {
			t.Errorf("missing entry %s", want)
		}
	}
	for _, unexpected := range []string{
		"AWS_ACCESS_KEY_ID=provisioner", "AWS_PROFILE=old", "INFRAWEAVE_TEST_S3_BUCKET=standing-bucket", "AZURE_CLIENT_ID=another-principal",
	} {
		if slices.Contains(env, unexpected) {
			t.Errorf("inherited entry %s", unexpected)
		}
	}
}

func TestUnitAzureFixturePassesOnlyItsTestIdentity(t *testing.T) {
	t.Parallel()
	env := fixtureEnvironment([]string{
		"ARM_CLIENT_ID=provisioner", "ARM_CLIENT_SECRET=fixture-secret", "ARM_OIDC_TOKEN=fixture-assertion",
		"AZURE_CONFIG_DIR=/provisioner", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=fixture-runner-token", "PATH=/usr/bin",
		"AWS_CONFIG_FILE=/provisioner/config", "AWS_SHARED_CREDENTIALS_FILE=/provisioner/credentials",
	}, "azure", "tester", "/test-cli", nil)
	want := []string{
		"PATH=/usr/bin", "GOWORK=off", "INFRAWEAVE_TEST_CLOUD_IDENTITY=tester",
		"AZURE_CONFIG_DIR=/test-cli", "AZURE_TOKEN_CREDENTIALS=AzureCLICredential",
	}
	if !slices.Equal(env, want) {
		t.Fatalf("fixture tests must use only their own Azure credentials, got %v", env)
	}
}

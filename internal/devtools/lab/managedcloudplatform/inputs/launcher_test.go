package inputs_test

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
)

// Made-up launcher values of the three clouds' workers-identity roots.
const (
	launcherRoleName  = "iw-workers-launcher"
	launcherRoleARN   = "arn:aws:iam::123456789012:role/infraweave-launcher/iw-workers-launcher"
	azureLauncherARN  = "arn:aws:iam::123456789012:role/infraweave-azure/infraweave-azure-launcher"
	gcpLauncherARN    = "arn:aws:iam::123456789012:role/infraweave-gcp/infraweave-gcp-launcher"
	launcherID        = "/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/infraweave-workers-ci-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/infraweave-lab-launcher"
	launcherClient    = "00000000-0000-0000-0000-000000000005"
	launcherObject    = "00000000-0000-0000-0000-000000000006"
	launcherAccount   = "infraweave-lab-launcher@fake-lab-project.iam.gserviceaccount.com"
	launcherUniqueID  = "100000000000000000002"
	launcherNotAField = " is not a field of launcherIdentity"
)

// launcherKeys are each cloud's launcher_inputs output, as JSON values.
func launcherKeys() map[string]map[string]any {
	return map[string]map[string]any{
		inputs.CloudAWS: {"launcherIdentity": map[string]any{
			"roleName": launcherRoleName, "roleArn": launcherRoleARN,
			"hostRoleArns": map[string]any{"azure": azureLauncherARN, "gcp": gcpLauncherARN},
		}},
		inputs.CloudAzure: {"launcherIdentity": map[string]any{"id": launcherID, "clientId": launcherClient, "principalId": launcherObject}},
		inputs.CloudGCP:   {"launcherIdentity": map[string]any{"serviceAccount": launcherAccount, "uniqueId": launcherUniqueID}},
	}
}

// withLauncher is the fixture with cloud's server and launcher keys,
// changed by mutate.
func withLauncher(t *testing.T, cloud string, mutate func(map[string]any)) map[string]any {
	t.Helper()
	return withServer(t, cloud, func(v map[string]any) {
		maps.Copy(v, launcherKeys()[cloud])
		if mutate != nil {
			mutate(v)
		}
	})
}

// launcherClouds are the three clouds' inputs with every server and
// launcher key, less what drop names as "<cloud> <key> <field>".
func launcherClouds(t *testing.T, drop ...string) inputs.Clouds {
	t.Helper()
	out := inputs.Clouds{}
	for _, cloud := range []string{inputs.CloudAWS, inputs.CloudAzure, inputs.CloudGCP} {
		v := withLauncher(t, cloud, func(v map[string]any) {
			for _, d := range drop {
				if f := strings.Fields(d); f[0] == cloud {
					delete(obj(v, f[1]), f[2])
				}
			}
		})
		c, err := inputs.Parse(encode(t, v), cloud, true, keys)
		if err != nil {
			t.Fatal(err)
		}
		out[cloud] = c
	}
	return out
}

func TestUnitLauncherIdentityInputsAreValidatedForForm(t *testing.T) {
	t.Run("each cloud's launcher_inputs are read", func(t *testing.T) {
		got := launcherClouds(t)
		want := map[string]inputs.LauncherIdentity{
			inputs.CloudAWS: {
				RoleName: launcherRoleName, RoleARN: launcherRoleARN,
				HostRoleARNs: inputs.ByHost{Azure: azureLauncherARN, GCP: gcpLauncherARN},
			},
			inputs.CloudAzure: {ID: launcherID, ClientID: launcherClient, PrincipalID: launcherObject},
			inputs.CloudGCP:   {ServiceAccount: launcherAccount, UniqueID: launcherUniqueID},
		}
		for cloud, w := range want {
			if got[cloud].LauncherIdentity != w {
				t.Errorf("%s: %+v, want %+v", cloud, got[cloud].LauncherIdentity, w)
			}
		}
	})
	t.Run("a null field is absent", func(t *testing.T) {
		v := withLauncher(t, inputs.CloudAWS, func(v map[string]any) { obj(v, "launcherIdentity", "hostRoleArns")["gcp"] = nil })
		c, err := inputs.Parse(encode(t, v), inputs.CloudAWS, true, keys)
		if err != nil || c.LauncherIdentity.HostRoleARNs.GCP != "" || c.LauncherIdentity.HostRoleARNs.Azure != azureLauncherARN {
			t.Errorf("Parse = %+v, %v", c.LauncherIdentity, err)
		}
	})
	refused := map[string]struct {
		cloud  string
		mutate func(map[string]any)
		want   string
	}{
		"a malformed role name": {inputs.CloudAWS, func(v map[string]any) { obj(v, "launcherIdentity")["roleName"] = "a role" }, "launcherIdentity.roleName " + malformed},
		"a malformed role ARN": {
			inputs.CloudAWS, func(v map[string]any) { obj(v, "launcherIdentity")["roleArn"] = "arn:aws:iam::12:role/x" }, "launcherIdentity.roleArn " + malformed,
		},
		"another role's ARN": {inputs.CloudAWS, func(v map[string]any) { obj(v, "launcherIdentity")["roleName"] = "iw-workers-other" }, "names another role"},
		"a malformed host role": {
			inputs.CloudAWS, func(v map[string]any) { obj(v, "launcherIdentity", "hostRoleArns")["azure"] = "role/x" }, "launcherIdentity.hostRoleArns.azure " + malformed,
		},
		"a malformed identity ID": {
			inputs.CloudAzure, func(v map[string]any) { obj(v, "launcherIdentity")["id"] = "infraweave-lab-launcher" }, "launcherIdentity.id " + malformed,
		},
		"an upper-case principal ID": {
			inputs.CloudAzure,
			func(v map[string]any) {
				obj(v, "launcherIdentity")["principalId"] = "ABCDEF00-0000-0000-0000-000000000006"
			},
			"launcherIdentity.principalId " + malformed,
		},
		"a malformed account": {
			inputs.CloudGCP, func(v map[string]any) { obj(v, "launcherIdentity")["serviceAccount"] = "launcher@example.com" }, "launcherIdentity.serviceAccount " + malformed,
		},
		"a short unique ID": {inputs.CloudGCP, func(v map[string]any) { obj(v, "launcherIdentity")["uniqueId"] = "1234" }, "launcherIdentity.uniqueId " + malformed},
		"another cloud's field": {
			inputs.CloudGCP, func(v map[string]any) { obj(v, "launcherIdentity")["clientId"] = launcherClient }, "launcherIdentity.clientId" + launcherNotAField,
		},
		"a server field": {
			inputs.CloudAWS, func(v map[string]any) { obj(v, "launcherIdentity")["webIdentityIssuer"] = issuer }, "launcherIdentity.webIdentityIssuer" + launcherNotAField,
		},
		"a number": {
			inputs.CloudGCP, func(v map[string]any) { obj(v, "launcherIdentity")["uniqueId"] = 1 }, "launcherIdentity must be an object of strings: uniqueId is not a string",
		},
	}
	for name, c := range refused {
		v := withLauncher(t, c.cloud, c.mutate)
		_, err := inputs.Parse(encode(t, v), c.cloud, true, keys)
		if !errors.Is(err, inputs.ErrInputs) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want ErrInputs saying %q", name, err, c.want)
		}
		for _, secret := range []string{"123456789012", launcherClient, launcherUniqueID, "fake-lab-project"} {
			if err != nil && strings.Contains(err.Error(), secret) {
				t.Errorf("%s: the error prints a value: %v", name, err)
			}
		}
	}
	v := withLauncher(t, inputs.CloudAWS, nil)
	delete(v, "serverIdentity")
	delete(v, "serverTrust")
	if _, err := inputs.Parse(encode(t, v), "fixture", true, keys); !errors.Is(err, inputs.ErrInputs) ||
		!strings.Contains(err.Error(), "launcherIdentity is for the aws, azure and gcp inputs alone") {
		t.Errorf("a cloud without a launcher identity: %v", err)
	}
	v = fixture(t)
	obj(v, "deployment")["launcher"] = map[string]any{"role_arn": launcherRoleARN}
	if _, err := inputs.Parse(encode(t, v), inputs.CloudAWS, true, keys); !errors.Is(err, inputs.ErrInputs) {
		t.Errorf("an inputs file that sets the launcher variable: %v", err)
	}
}

func TestUnitLauncherComposesEachWorkerPoolCloudsVariable(t *testing.T) {
	c := launcherClouds(t)
	want := map[string]map[string]string{
		inputs.CloudAWS: {"role_arn": launcherRoleARN, "web_identity_issuer": issuer},
		inputs.CloudAzure: {
			"identity_id": launcherID, "client_id": launcherClient, "principal_id": launcherObject,
			"aws_role_arn": azureLauncherARN, "aws_audience": operatorClient,
		},
		inputs.CloudGCP: {"service_account": launcherAccount, "unique_id": launcherUniqueID, "aws_role_arn": gcpLauncherARN},
	}
	for cloud, w := range want {
		got, err := c.Launcher(cloud)
		if err != nil || !maps.Equal(got, w) {
			t.Errorf("Launcher(%s) = %v, %v; want %v", cloud, got, err, w)
		}
		if missing, err := c.LauncherMissing(cloud); err != nil || len(missing) != 0 {
			t.Errorf("LauncherMissing(%s) = %v, %v", cloud, missing, err)
		}
	}
	// Without the aws host role and the azure launcher's client ID, the
	// azure launcher is incomplete and names both.
	c = launcherClouds(t, "aws launcherIdentity hostRoleArns", "azure launcherIdentity clientId")
	if got, err := c.Launcher(inputs.CloudAzure); err != nil || len(got) != 0 {
		t.Errorf("an incomplete azure launcher = %v, %v", got, err)
	}
	missing, err := c.LauncherMissing(inputs.CloudAzure)
	if want := []string{"aws: launcherIdentity.hostRoleArns.azure", "azure: launcherIdentity.clientId"}; err != nil || !slices.Equal(missing, want) {
		t.Errorf("LauncherMissing(azure) = %v, %v; want %v", missing, err, want)
	}
	delete(c, inputs.CloudAWS)
	if missing, _ := c.LauncherMissing(inputs.CloudGCP); !slices.Equal(missing, []string{"aws: the inputs file"}) {
		t.Errorf("LauncherMissing(gcp) without aws inputs = %v", missing)
	}
	for _, f := range []func(string) error{
		func(cloud string) error { _, err := c.Launcher(cloud); return err },
		func(cloud string) error { _, err := c.LauncherMissing(cloud); return err },
	} {
		if err := f("local-machine"); !errors.Is(err, inputs.ErrInputs) {
			t.Errorf("a cloud of no launcher identity: %v", err)
		}
	}
}

// leafPaths are the dotted paths of the string leaves of v below prefix.
func leafPaths(v map[string]any, prefix string) []string {
	var out []string
	for k, x := range v {
		if inner, ok := x.(map[string]any); ok {
			out = append(out, leafPaths(inner, prefix+k+".")...)
			continue
		}
		out = append(out, prefix+k)
	}
	slices.Sort(out)
	return out
}

// The fields each cloud's launcherIdentity takes are exactly those of a
// launcherIdentity Parse reads in full, and a cloud without launchers
// takes none.
func TestUnitLauncherIdentityFieldsAreWhatParseReads(t *testing.T) {
	launcherClouds(t)
	for cloud, keys := range launcherKeys() {
		want := leafPaths(keys["launcherIdentity"].(map[string]any), "") //nolint:forcetypeassert // the fixture's own shape
		if got := inputs.LauncherIdentityFields(cloud); !slices.Equal(got, want) {
			t.Errorf("LauncherIdentityFields(%s) = %q, want %q", cloud, got, want)
		}
	}
	if got := inputs.LauncherIdentityFields("github"); len(got) != 0 {
		t.Errorf("LauncherIdentityFields(github) = %q, want none", got)
	}
}

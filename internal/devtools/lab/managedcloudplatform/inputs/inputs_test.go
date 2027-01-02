package inputs_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	testdata = "internal/devtools/lab/managedcloudplatform/inputs/testdata"
	owner    = "iw-lab-0123456789abcdef0123456789abcdef"
	// shortID is the first 10 hex of owner's SHA-256.
	shortID = "4f27ed7b8e"
	// account is the fixture's made-up account identifier, which no
	// error may print.
	account = "123456789012"
)

// keys are a made-up cloud's identifiers.
var keys = []provider.Key{
	{Name: "account_id", Pattern: regexp.MustCompile(`^[0-9]{12}$`)},
	{Name: "region", Pattern: regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]$`)},
	{Name: "tier", Pattern: regexp.MustCompile(`^[a-z-]+$`), Optional: true},
}

// fixture returns testdata/hosting.json decoded, with its setup naming an
// absolute credentials path under a fresh directory.
func fixture(t *testing.T) map[string]any {
	t.Helper()
	raw, err := fs.ReadFile(repofiles.FS(t, testdata), "hosting.json")
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	creds := obj(v, "setup", "pool_credentials")
	creds["public"] = filepath.Join(t.TempDir(), "public.json")
	return v
}

// obj walks v's nested objects along path.
func obj(v map[string]any, path ...string) map[string]any {
	for _, p := range path {
		v = v[p].(map[string]any) //nolint:forcetypeassert // the fixture's shape
	}
	return v
}

// pool is the fixture's pool i.
func pool(v map[string]any, i int) map[string]any {
	return obj(v, "deployment")["pools"].([]any)[i].(map[string]any) //nolint:forcetypeassert // the fixture's shape
}

func encode(t *testing.T, v map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func parse(t *testing.T, v map[string]any, hosting bool) (inputs.Cloud, error) {
	t.Helper()
	return inputs.Parse(encode(t, v), "fixture", hosting, keys)
}

// refuses checks that each mutation of the fixture fails with ErrInputs
// and a message holding its want, and never the account identifier.
func refuses(t *testing.T, hosting bool, cases map[string]struct {
	mutate func(map[string]any)
	want   string
},
) {
	t.Helper()
	for name, c := range cases {
		v := fixture(t)
		c.mutate(v)
		_, err := parse(t, v, hosting)
		if !errors.Is(err, inputs.ErrInputs) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want ErrInputs saying %q", name, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), account) {
			t.Errorf("%s: the error prints the account: %v", name, err)
		}
	}
}

type cases = map[string]struct {
	mutate func(map[string]any)
	want   string
}

func TestUnitParseArgumentsRequiresEveryCloudOnce(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	got, err := inputs.ParseArguments([]string{"one=" + a, "two=" + b}, []string{"one", "two"})
	if err != nil || got["one"] != a || got["two"] != b {
		t.Fatalf("ParseArguments = %v, %v", got, err)
	}
	for name, args := range map[string][]string{
		"no separator": {"one", "two=" + b},
		"relative":     {"one=a.json", "two=" + b},
		"unknown":      {"one=" + a, "two=" + b, "three=" + b},
		"twice":        {"one=" + a, "one=" + b, "two=" + b},
		"missing":      {"one=" + a},
		"empty cloud":  {"=" + a, "two=" + b},
	} {
		if _, err := inputs.ParseArguments(args, []string{"one", "two"}); !errors.Is(err, inputs.ErrInputs) {
			t.Errorf("%s: %v; want ErrInputs", name, err)
		}
	}
}

// write writes data to a file of mode in a fresh directory.
func write(t *testing.T, data []byte, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "inputs.json")
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// A file others may read is refused, as is every file on Windows, which
// reports no owner-only mode; a private one is read and digested.
func TestUnitReadRefusesAReadableByOthersFile(t *testing.T) {
	raw := encode(t, fixture(t))
	if _, err := inputs.Read(write(t, raw, 0o644), "fixture", true, keys); !errors.Is(err, inputs.ErrInputs) ||
		!strings.Contains(err.Error(), "private (0600)") {
		t.Errorf("a 0644 file: %v", err)
	}
	if _, err := inputs.Read(filepath.Join(t.TempDir(), "missing.json"), "fixture", true, keys); !errors.Is(err, inputs.ErrInputs) ||
		!strings.Contains(err.Error(), "unreadable") {
		t.Errorf("a missing file: %v", err)
	}
	if _, err := inputs.Read(t.TempDir(), "fixture", true, keys); !errors.Is(err, inputs.ErrInputs) {
		t.Errorf("a directory: %v", err)
	}
	c, err := inputs.Read(write(t, raw, 0o600), "fixture", true, keys)
	if runtime.GOOS == "windows" {
		if err == nil {
			t.Error("Windows read a file without an owner-only mode")
		}
		return
	}
	if err != nil || len(c.SHA256) != 64 || c.Identifiers["account_id"] != account || c.Cloud != "fixture" {
		t.Errorf("Read = %+v, %v", c, err)
	}
}

func TestUnitReadRefusesAnOversizedFile(t *testing.T) {
	v := fixture(t)
	obj(v, "deployment")["padding"] = strings.Repeat("x", inputs.InputLimit)
	if _, err := inputs.Read(write(t, encode(t, v), 0o600), "fixture", true, keys); !errors.Is(err, inputs.ErrInputs) ||
		!strings.Contains(err.Error(), "at most 65536 bytes") {
		t.Errorf("an oversized file: %v", err)
	}
}

func TestUnitReadRefusesAPrivateKey(t *testing.T) {
	refuses(t, true, cases{
		"in a variable": {func(v map[string]any) { obj(v, "deployment")["token"] = "-----BEGIN EC PRIVATE KEY-----" }, "private key"},
	})
	for name, raw := range map[string]string{"not json": "{", "an array": "[]", "trailing": "{} {}", "null": "null"} {
		if _, err := inputs.Parse([]byte(raw), "fixture", false, keys); !errors.Is(err, inputs.ErrInputs) || !strings.Contains(err.Error(), "not a JSON object") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The file holds exactly its keys, and the cloud key satisfies the
// provider's identifiers.
func TestUnitReadRefusesTheWrongKeys(t *testing.T) {
	refuses(t, true, cases{
		"hosting missing":     {func(v map[string]any) { delete(v, "hosting") }, "hosting is missing"},
		"cluster missing":     {func(v map[string]any) { delete(v, "cluster") }, "cluster is missing"},
		"unknown key":         {func(v map[string]any) { v["platform"] = map[string]any{} }, "platform is not a key"},
		"cloud not an object": {func(v map[string]any) { v["cloud"] = []any{} }, "cloud must be an object"},
		"identifier":          {func(v map[string]any) { obj(v, "cloud")["account_id"] = "12" }, "account_id is malformed"},
		"identifier missing":  {func(v map[string]any) { delete(obj(v, "cloud"), "region") }, "region is missing"},
		"identifier unknown":  {func(v map[string]any) { obj(v, "cloud")["tenant"] = "x" }, "tenant is not an identifier"},
		"stage shape":         {func(v map[string]any) { v["deployment"] = []any{} }, "deployment must be an object"},
		"hosting shape":       {func(v map[string]any) { v["hosting"] = []any{} }, "hosting must be an object"},
		"no zone":             {func(v map[string]any) { delete(obj(v, "hosting"), "zone_name") }, "hosting names no DNS zone"},
		"bad zone":            {func(v map[string]any) { obj(v, "hosting")["zone_name"] = "Not A Zone" }, "hosting names no DNS zone"},
	})
	v := fixture(t)
	obj(v, "cloud")["tier"] = "standard"
	if _, err := parse(t, v, true); err != nil {
		t.Errorf("an optional identifier: %v", err)
	}
}

// No section sets a variable the tool sets.
func TestUnitReadRefusesReservedVariables(t *testing.T) {
	c := cases{}
	for section, names := range map[string][]string{
		"hosting":    {"ownership", "operator_keys", "image", "domain_name", "coverage", "task_role_name", "identity_id", "cloud_identity"},
		"cluster":    {"ownership", "cloud", "cluster_stage"},
		"deployment": {"ownership", "cloud", "cluster_stage", "server", "module_revision", "artifacts", "coverage"},
	} {
		for _, name := range names {
			c[section+"."+name] = struct {
				mutate func(map[string]any)
				want   string
			}{func(v map[string]any) { obj(v, section)[name] = map[string]any{} }, section + " may not set " + name}
		}
	}
	refuses(t, true, c)
}

func TestUnitReadRefusesANameInCreateMode(t *testing.T) {
	refuses(t, true, cases{
		"cluster":    {func(v map[string]any) { obj(v, "cluster", "cluster")["name"] = "iw-workers-run" }, "cluster.cluster.name is derived"},
		"deployment": {func(v map[string]any) { obj(v, "deployment", "cluster")["name"] = "iw-workers-run" }, "deployment.cluster.name is derived"},
		"id":         {func(v map[string]any) { obj(v, "deployment", "cluster")["existing_id"] = "arn" }, "existing_id is for existing mode"},
		"mode":       {func(v map[string]any) { obj(v, "deployment", "cluster")["mode"] = "adopt" }, "create or existing"},
		"no cluster": {func(v map[string]any) { delete(obj(v, "deployment"), "cluster") }, "deployment.cluster is missing"},
		"shape":      {func(v map[string]any) { obj(v, "cluster")["cluster"] = []any{} }, "cluster.cluster must be an object"},
	})
}

func TestUnitReadRequiresNameAndIDInExistingMode(t *testing.T) {
	existing := func(v map[string]any) {
		for _, stage := range []string{"cluster", "deployment"} {
			c := obj(v, stage, "cluster")
			c["mode"], c["name"], c["existing_id"] = "existing", "iw-workers-run", "arn:fixture:cluster/iw-workers-run"
		}
	}
	refuses(t, true, cases{
		"no name": {func(v map[string]any) { existing(v); delete(obj(v, "cluster", "cluster"), "name") }, "cluster.cluster.name is missing"},
		"no id":   {func(v map[string]any) { existing(v); delete(obj(v, "deployment", "cluster"), "existing_id") }, "existing_id is missing"},
		"bad name": {
			func(v map[string]any) { existing(v); obj(v, "deployment", "cluster")["name"] = "-x" },
			"deployment.cluster.name is missing or malformed",
		},
		"two clusters": {func(v map[string]any) { existing(v); obj(v, "deployment", "cluster")["name"] = "other" }, "different clusters"},
	})
	v := fixture(t)
	existing(v)
	c, err := parse(t, v, true)
	if err != nil || c.ClusterName(owner, "iw-workers-") != "iw-workers-run" || !c.Existing() {
		t.Errorf("an existing cluster: %v, %v", c.ClusterName(owner, "iw-workers-"), err)
	}
}

func TestUnitReadRefusesAccountOrSpaceOnAManagedPool(t *testing.T) {
	refuses(t, true, cases{
		"account":   {func(v map[string]any) { pool(v, 0)["account"] = "01JACC0VNTS000000000000000" }, "a Managed pool may not set account"},
		"space":     {func(v map[string]any) { pool(v, 0)["space"] = "run-space" }, "a Managed pool may not set space"},
		"capacity":  {func(v map[string]any) { pool(v, 0)["capacity"] = 0 }, "pools[0].capacity must be a whole number of at least 1"},
		"fraction":  {func(v map[string]any) { pool(v, 0)["capacity"] = 1.5 }, "pools[0].capacity"},
		"unbounded": {func(v map[string]any) { delete(pool(v, 1), "capacity") }, "pools[1].capacity"},
		"mode":      {func(v map[string]any) { pool(v, 0)["mode"] = "Shared" }, "pools[0].mode must be Managed, Existing or Public"},
		"no pools":  {func(v map[string]any) { obj(v, "deployment")["pools"] = []any{} }, "deployment.pools must list the pools"},
		"no list":   {func(v map[string]any) { delete(obj(v, "deployment"), "pools") }, "deployment.pools must list the pools"},
		"null pool": {func(v map[string]any) { obj(v, "deployment")["pools"] = []any{nil} }, "pools[0] must be an object"},
		"types":     {func(v map[string]any) { pool(v, 0)["mode"] = 1 }, "pools[0] has a field of the wrong type"},
	})
	v := fixture(t)
	p := pool(v, 1)
	p["mode"], p["account"], p["space"] = "Existing", "01JACC0VNTS000000000000000", "run-space"
	c, err := parse(t, v, true)
	if err != nil || c.PoolCapacity() != 3 || c.Pools[1] != (inputs.Pool{Name: "public", Mode: "Existing", Capacity: 2}) {
		t.Errorf("an Existing pool with its account and space: %+v, %v", c.Pools, err)
	}
}

// One inputs file per cloud serves every hosting environment, so a worker
// cloud's file may carry its hosting section: it is held to the hosting
// rules all the same and then left unused, and a worker cloud's file
// without one is accepted too.
func TestUnitAnotherCloudsHostingInputsAreCheckedAndUnused(t *testing.T) {
	c, err := parse(t, fixture(t), false)
	if err != nil || c.Hosting != nil {
		t.Fatalf("a worker cloud's inputs with a valid hosting section: %+v, %v", c.Hosting, err)
	}
	if _, err := c.Zone(); !errors.Is(err, inputs.ErrInputs) {
		t.Errorf("Zone of a worker cloud: %v", err)
	}
	refuses(t, false, cases{
		"hosting shape": {func(v map[string]any) { v["hosting"] = []any{} }, "hosting must be an object"},
		"no zone":       {func(v map[string]any) { delete(obj(v, "hosting"), "zone_name") }, "hosting names no DNS zone"},
		"reserved":      {func(v map[string]any) { obj(v, "hosting")["image"] = "x" }, "hosting may not set image"},
	})
	v := fixture(t)
	delete(v, "hosting")
	if c, err := parse(t, v, false); err != nil || c.Hosting != nil {
		t.Errorf("a worker cloud's inputs without hosting: %+v, %v", c.Hosting, err)
	}
}

// Every refusal names the key and the rule; none prints a value.
func TestUnitReadNamesTheKeyAndNeverTheValue(t *testing.T) {
	v := fixture(t)
	obj(v, "cloud")["account_id"] = account + "0"
	_, err := parse(t, v, true)
	if err == nil || !strings.Contains(err.Error(), "account_id is malformed") || strings.Contains(err.Error(), account) {
		t.Errorf("a malformed account: %v", err)
	}
	v = fixture(t)
	obj(v, "deployment")["server"] = account
	_, err = parse(t, v, true)
	if err == nil || !strings.Contains(err.Error(), "deployment may not set server") || strings.Contains(err.Error(), account) {
		t.Errorf("a reserved variable: %v", err)
	}
}

// A created cluster is named by the prefix and the owner's short ID, and
// the deployment's domain is the short ID in the zone; the tool's own
// zone_name never reaches the hosting root.
func TestUnitClusterAndDomainNamesDeriveFromTheOwner(t *testing.T) {
	c, err := parse(t, fixture(t), true)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.ClusterName(owner, "iw-workers-"); got != "iw-workers-"+shortID || c.Existing() {
		t.Errorf("ClusterName = %q", got)
	}
	zone, err := c.Zone()
	if err != nil || zone != "zone.example.test" {
		t.Fatalf("Zone = %q, %v", zone, err)
	}
	if got := inputs.DomainName(owner, zone+"."); got != shortID+".zone.example.test" {
		t.Errorf("DomainName = %q", got)
	}
	if _, ok := c.Hosting["zone_name"]; ok || c.Hosting["route53_zone_id"] == nil {
		t.Errorf("hosting variables %v; want the root's alone", c.Hosting)
	}
	v := fixture(t)
	delete(obj(v, "hosting"), "zone_name")
	obj(v, "hosting")["dns_zone"] = map[string]any{"name": "zone.example.test", "resource_group_name": "dns"}
	c, err = parse(t, v, true)
	if zone, zerr := c.Zone(); err != nil || zerr != nil || zone != "zone.example.test" || c.Hosting["dns_zone"] == nil {
		t.Errorf("a zone object: %q, %v, %v", zone, err, zerr)
	}
}

// The setup names, by absolute path, a private file for exactly the
// Existing and Public pools, and needs the namespace its Secrets go in.
func TestUnitReadSetupNamesOnlyPrivateFiles(t *testing.T) {
	refuses(t, true, cases{
		"supplied controller": {func(v map[string]any) { obj(v, "setup")["management_credentials"] = "/m.json" }, "only pool_credentials"},
		"relative":            {func(v map[string]any) { obj(v, "setup", "pool_credentials")["public"] = "p.json" }, "pool_credentials.public is not an absolute path"},
		"managed file": {func(v map[string]any) {
			obj(v, "setup", "pool_credentials")["stable"] = obj(v, "setup", "pool_credentials")["public"]
		}, "names exactly the Existing and Public pools"},
		"public without":  {func(v map[string]any) { delete(obj(v, "setup", "pool_credentials"), "public") }, "names exactly the Existing and Public pools"},
		"namespace":       {func(v map[string]any) { delete(obj(v, "deployment"), "namespace") }, "setup_owned"},
		"namespace name":  {func(v map[string]any) { obj(v, "deployment", "namespace")["name"] = "Not_A_Label" }, "namespace.name"},
		"credentials ref": {func(v map[string]any) { delete(pool(v, 0), "credentials_ref") }, "pools[0].credentials_ref"},
		"shape":           {func(v map[string]any) { v["setup"] = []any{} }, "setup must be an object"},
		"files shape":     {func(v map[string]any) { obj(v, "setup")["pool_credentials"] = []any{} }, "pool_credentials must map"},
	})
	v := fixture(t)
	c, err := parse(t, v, true)
	if err != nil || c.Setup == nil || c.Setup.Namespace != "infraweave-workers" {
		t.Fatalf("Parse = %+v, %v", c.Setup, err)
	}
	path := c.Setup.PoolCredentials["public"]
	if _, err := inputs.ReadSetup(c.Setup); !errors.Is(err, inputs.ErrInputs) || !strings.Contains(err.Error(), "pool public") {
		t.Errorf("a missing credentials file: %v", err)
	}
	if err := os.WriteFile(path, []byte(`{"id": "x", "secret": "y"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := inputs.ReadSetup(c.Setup)
	if runtime.GOOS != "windows" && (err != nil || got["public"]["secret"] != "y") {
		t.Errorf("ReadSetup = %v, %v", got, err)
	}
	if _, err := inputs.ReadSetup(&inputs.Setup{PoolCredentials: map[string]string{"public": "p.json"}}); !errors.Is(err, inputs.ErrInputs) {
		t.Errorf("a relative credentials path: %v", err)
	}
	delete(v, "setup")
	if c, err := parse(t, v, true); err != nil || c.Setup != nil {
		t.Errorf("inputs without setup: %+v, %v", c.Setup, err)
	}
}

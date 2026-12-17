package reap_test

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/aws"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
)

// cloudFake answers a cloud CLI's commands from a handler that keeps the
// cloud's state, so a delete is visible to the readback that follows it.
// A command the handler does not answer fails with what it returns as its
// error text.
type cloudFake struct {
	mu     sync.Mutex
	handle func(args []string) (stdout string, ok bool)
	ran    []string
}

func (c *cloudFake) Start(s command.Spec) (command.Process, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ran = append(c.ran, strings.Join(s.Args, " "))
	out, ok := c.handle(s.Args)
	if !ok {
		// A refusal the handler words is the CLI's error text.
		if out == "" {
			out = "unexpected command"
		}
		_, _ = io.WriteString(stream(s.Stderr), out)
		return done(2), nil
	}
	_, _ = io.WriteString(stream(s.Stdout), out)
	return done(0), nil
}

func (c *cloudFake) commands() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.ran)
}

// reapWith reaps owners the store holds only a key of, through one real
// provider over its fake CLI, and returns the report.
func reapWith(t *testing.T, f *fixture, p provider.Provider, cloud string, ids map[string]string, owners ...string) reap.Report {
	t.Helper()
	registry := &provider.Registry{}
	registry.Register(p)
	raw, err := json.Marshal(ids)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), cloud+".json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, o := range owners {
		if err := f.store.Put(t.Context(), runstate.OwnerKey(o)+"/hosting/variables.tfvars.json", []byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	f.tools.Providers = registry
	f.settings.CloudIdentifiers = []string{cloud + "=" + path}
	return f.reap(t)
}

const (
	awsAccount = "210987654321"
	awsZone    = "ZLABZONE123"
)

// awsCloud holds a zone's records, as name and type.
func awsCloud(records ...[2]string) (*cloudFake, *[][2]string) {
	state := slices.Clone(records)
	c := &cloudFake{}
	c.handle = func(args []string) (string, bool) {
		argv := strings.Join(args, " ")
		switch {
		case strings.Contains(argv, "resourcegroupstaggingapi get-resources"):
			return `{"ResourceTagMappingList": []}`, true
		case strings.Contains(argv, "iam list-roles"):
			return `{"Roles": []}`, true
		case strings.Contains(argv, "iam list-open-id-connect-providers"):
			return `{"OpenIDConnectProviderList": []}`, true
		case strings.Contains(argv, "iam list-role-policies"), strings.Contains(argv, "iam get-role-policy"):
			return "An error occurred (NoSuchEntity)", false
		case strings.Contains(argv, "route53 get-hosted-zone"):
			return `{"HostedZone": {"Name": "runs.example.com."}}`, true
		case strings.Contains(argv, "route53 list-resource-record-sets"):
			var sets []map[string]any
			for _, r := range state {
				sets = append(sets, map[string]any{"Name": r[0], "Type": r[1], "TTL": 60})
			}
			out, _ := json.Marshal(map[string]any{"ResourceRecordSets": sets})
			return string(out), true
		case strings.Contains(argv, "route53 change-resource-record-sets"):
			var change changeRequest
			if json.Unmarshal([]byte(args[slices.Index(args, "--cli-input-json")+1]), &change) != nil {
				return "", false
			}
			gone := change.ChangeBatch.Changes[0].ResourceRecordSet
			state = slices.DeleteFunc(state, func(r [2]string) bool { return r[0] == gone.Name && r[1] == gone.Type })
			return `{"ChangeInfo": {"Status": "PENDING"}}`, true
		}
		return "", false
	}
	return c, &state
}

func awsIdentifiers() map[string]string {
	return map[string]string{aws.AccountKey: awsAccount, aws.RegionKey: "eu-west-1", aws.ZoneKey: awsZone}
}

// Route 53 records carry no tags, so an orphaned one is the owner's only
// by the names its run derives: the owner's short ID below the zone.
func TestUnitReapDeletesAnOrphanedRouteRecordOfTheOwnerAndNoOthers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	owner, other := "iw-lab-0040", "iw-lab-0041"
	short := journal.ShortID(owner)
	mine := [][2]string{{short + ".runs.example.com.", "A"}, {"_validation." + short + ".runs.example.com.", "CNAME"}}
	kept := [][2]string{
		{journal.ShortID(other) + ".runs.example.com.", "A"},
		{short + "x.runs.example.com.", "A"},
		{"x" + short + ".runs.example.com.", "A"},
		{short[:8] + ".runs.example.com.", "A"},
		{"a." + short + ".runs.example.org.", "A"},
		{short + ".runs.example.com.", "NS"},
	}
	cloud, state := awsCloud(slices.Concat(mine, kept)...)
	p := aws.New(provider.CLI{Commands: cloud}, t.TempDir())
	r := reapWith(t, f, p, "aws", awsIdentifiers(), owner)
	o := ownerOf(t, r, owner)
	if o.Decision != reap.DecisionReaped || len(o.Deleted) != 2 || !r.Passed {
		t.Errorf("%+v passed=%t", o, r.Passed)
	}
	if !slices.Equal(*state, kept) {
		t.Errorf("the zone holds %v, want only %v", *state, kept)
	}
}

// changeRequest is the Route 53 change the aws provider sends.
type changeRequest struct {
	ChangeBatch struct {
		Changes []struct {
			ResourceRecordSet struct {
				Name string `json:"Name"` //nolint:tagliatelle // the aws CLI's field name
				Type string `json:"Type"` //nolint:tagliatelle // the aws CLI's field name
			} `json:"ResourceRecordSet"` //nolint:tagliatelle // the aws CLI's field name
		} `json:"Changes"` //nolint:tagliatelle // the aws CLI's field name
	} `json:"ChangeBatch"` //nolint:tagliatelle // the aws CLI's field name
}

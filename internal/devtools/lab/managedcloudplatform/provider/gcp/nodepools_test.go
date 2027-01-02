package gcp_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/gcp"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const workersIdentity = "test/terraform/cloud/workers-identity/gcp/main.tf"

// groupURL is the URL GKE names a node pool's instance group by in zone.
func groupURL(zone, name string) string {
	return "https://www.googleapis.com/compute/v1/projects/" + project + "/zones/" + zone + "/instanceGroupManagers/" + name
}

// workersCluster is a GKE cluster as gcloud lists it: one node pool with
// an instance group in each of the region's three zones.
func workersCluster() map[string]any {
	urls := make([]string, 0, 3)
	for _, z := range []string{"b", "c", "d"} {
		urls = append(urls, groupURL(where+"-"+z, "gke-iw-workers-pool-"+z+"-grp"))
	}
	return map[string]any{
		"name": "iw-workers-" + short(ownerA), "location": where,
		"nodePools": []map[string]any{{"name": "workers", "instanceGroupUrls": urls}},
	}
}

func group(size int, stable bool) map[string]any {
	return map[string]any{"targetSize": size, "status": map[string]any{"isStable": stable}}
}

func resizes(commands []string) []string {
	var out []string
	for _, c := range commands {
		if strings.Contains(c, "instance-groups managed resize") {
			out = append(out, c)
		}
	}
	return out
}

// A drain lists the clusters labelled with the owner, resizes each of
// their node pools' instance groups to 0 in its own zone and returns once
// every group reads back stable at size 0.
func TestUnitDrainNodePoolsScalesEveryInstanceGroupToZeroUntilStable(t *testing.T) {
	t.Parallel()
	p, rec := adapter(t,
		say("container clusters list", []any{workersCluster()}),
		say("instance-groups managed describe gke-iw-workers-pool-b-grp", group(0, true)),
		say("instance-groups managed describe", group(1, false)),
		providertest.Rule{CLI: "gcloud", Match: []string{"instance-groups managed resize"}},
	)
	p.PollInterval = time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	err := p.DrainNodePools(ctx, ids, ownerA)
	if !errors.Is(err, gcp.ErrUnstable) {
		t.Fatalf("DrainNodePools with two groups never at 0 = %v, want ErrUnstable", err)
	}
	commands := rec.Commands()
	if want := "gcloud container clusters list --project " + project + " --filter resourceLabels.io_infraweave_lab_owner=" + ownerA + " --format=json"; commands[0] != want {
		t.Errorf("first command %q, want %q", commands[0], want)
	}
	for _, z := range []string{"c", "d"} {
		want := "gcloud compute instance-groups managed resize gke-iw-workers-pool-" + z + "-grp --size 0 --zone " + where + "-" + z + " --project " + project + " --format=json"
		if !slices.Contains(commands, want) {
			t.Errorf("no %q in %q", want, commands)
		}
	}
	if slices.ContainsFunc(resizes(commands), func(c string) bool { return strings.Contains(c, "pool-b-grp") }) {
		t.Errorf("the group already at 0 was resized: %q", resizes(commands))
	}

	p, rec = adapter(t,
		say("container clusters list", []any{workersCluster(), map[string]any{"name": "no-pools"}}),
		say("instance-groups managed describe gke-iw-workers-pool-d-grp", group(0, true)),
		deny("instance-groups managed describe gke-iw-workers-pool-c-grp", "ERROR: The resource 'x' was not found"),
		say("instance-groups managed describe", group(0, true)),
	)
	if err := p.DrainNodePools(t.Context(), ids, ownerA); err != nil {
		t.Fatalf("DrainNodePools with every group stable at 0 or gone = %v", err)
	}
	if got := resizes(rec.Commands()); len(got) != 0 {
		t.Errorf("groups already drained were resized: %q", got)
	}

	p, rec = adapter(t, say("container clusters list", []any{}))
	if err := p.DrainNodePools(t.Context(), ids, ownerA); err != nil || len(rec.Commands()) != 1 {
		t.Errorf("DrainNodePools with no labelled cluster = %v after %q", err, rec.Commands())
	}
}

// A group that never settles fails the drain once its context ends,
// naming the group by its zone and name and never by its project.
func TestUnitAnInstanceGroupThatNeverSettlesFailsTheDrainNamingIt(t *testing.T) {
	t.Parallel()
	p, _ := adapter(t,
		say("container clusters list", []any{workersCluster()}),
		say("instance-groups managed describe gke-iw-workers-pool-b-grp", group(0, false)),
		say("instance-groups managed describe", group(0, true)),
	)
	p.PollInterval = time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	err := p.DrainNodePools(ctx, ids, ownerA)
	if !errors.Is(err, gcp.ErrUnstable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("DrainNodePools = %v, want ErrUnstable at the deadline", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Errorf("the drain returned %s after its deadline", elapsed)
	}
	if msg := err.Error(); !strings.Contains(msg, where+"-b/gke-iw-workers-pool-b-grp") || strings.Contains(msg, project) {
		t.Errorf("the failure %q does not name the unstable group by its zone alone", msg)
	}
}

// A drain never reaches a group outside the identifiers' project or one
// whose URL it cannot read, and refuses what it cannot build a command
// from; a cluster listing that fails is unavailable, never empty.
func TestUnitDrainNodePoolsRefusesWhatItCannotRead(t *testing.T) {
	t.Parallel()
	foreign := workersCluster()
	foreign["nodePools"] = []map[string]any{{"instanceGroupUrls": []string{
		"https://www.googleapis.com/compute/v1/projects/other-main-project/zones/" + where + "-b/instanceGroupManagers/gke-x-grp",
	}}}
	for name, cluster := range map[string]map[string]any{
		"another project": foreign,
		"a malformed URL": {"nodePools": []map[string]any{{"instanceGroupUrls": []string{"not-a-url"}}}},
		"a flag as a zone": {"nodePools": []map[string]any{{"instanceGroupUrls": []string{
			"https://www.googleapis.com/compute/v1/projects/" + project + "/zones/--zone/instanceGroupManagers/gke-x-grp",
		}}}},
	} {
		p, rec := adapter(t, say("container clusters list", []any{cluster}))
		if err := p.DrainNodePools(t.Context(), ids, ownerA); !errors.Is(err, gcp.ErrMalformed) {
			t.Errorf("%s: DrainNodePools = %v, want ErrMalformed", name, err)
		}
		if len(rec.Commands()) != 1 {
			t.Errorf("%s: ran %q", name, rec.Commands())
		}
	}
	p, _ := adapter(t, deny("container clusters list", "PERMISSION_DENIED"))
	if err := p.DrainNodePools(t.Context(), ids, ownerA); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("DrainNodePools with a denied listing = %v, want ErrUnavailable", err)
	}
	p, _ = adapter(t)
	if err := p.DrainNodePools(t.Context(), ids, "owner with spaces"); !errors.Is(err, gcp.ErrMalformed) {
		t.Errorf("DrainNodePools with a malformed owner = %v", err)
	}
	if err := p.DrainNodePools(t.Context(), provider.Identifiers{}, ownerA); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("DrainNodePools without identifiers = %v", err)
	}
	p, _ = adapter(t,
		say("container clusters list", []any{workersCluster()}),
		deny("instance-groups managed describe", "PERMISSION_DENIED"),
	)
	if err := p.DrainNodePools(t.Context(), ids, ownerA); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("DrainNodePools with an unreadable group = %v, want ErrUnavailable", err)
	}
	p, _ = adapter(t,
		say("container clusters list", []any{workersCluster()}),
		say("instance-groups managed describe", group(1, false)),
		deny("instance-groups managed resize", "PERMISSION_DENIED"),
	)
	if err := p.DrainNodePools(t.Context(), ids, ownerA); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("DrainNodePools with a refused resize = %v, want ErrUnavailable", err)
	}
}

// The reaper's delete of a cluster drains its node pools' instance groups
// before it deletes the cluster, whose delete would otherwise wait on a
// group that cannot reach its size.
func TestUnitDeleteDrainsAClustersNodePoolsBeforeTheDelete(t *testing.T) {
	t.Parallel()
	id := gid("container.googleapis.com", "locations/"+where+"/clusters/iw-workers-"+short(ownerA))
	p, rec := adapter(t,
		say("container clusters describe", workersCluster()),
		say("instance-groups managed describe", group(0, true)),
		providertest.Rule{CLI: "gcloud", Match: []string{"clusters delete"}},
	)
	p.PollInterval = time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	err := p.Delete(ctx, ids, provider.Resource{Kind: "container:cluster", ID: id, Owner: ownerA})
	if !errors.Is(err, gcp.ErrNotDeleted) {
		t.Fatalf("Delete of a cluster that stays = %v, want ErrNotDeleted", err)
	}
	commands := rec.Commands()
	if want := "gcloud container clusters describe iw-workers-" + short(ownerA) + " --location " + where + " --project " + project + " --format=json"; commands[0] != want {
		t.Errorf("first command %q, want %q", commands[0], want)
	}
	drained := slices.IndexFunc(commands, func(c string) bool { return strings.Contains(c, "managed describe gke-iw-workers-pool-d-grp") })
	deleted := slices.IndexFunc(commands, func(c string) bool { return strings.Contains(c, "clusters delete") })
	if drained < 0 || deleted < drained {
		t.Errorf("commands %q, want every group read back before the delete", commands)
	}
	if slices.ContainsFunc(commands, func(c string) bool { return strings.Contains(c, "describe") && strings.Contains(c, "--async") }) {
		t.Errorf("a readback took the delete's --async: %q", commands)
	}

	p, rec = adapter(t,
		say("container clusters describe", workersCluster()),
		say("instance-groups managed describe", group(0, false)),
	)
	p.PollInterval = time.Millisecond
	ctx, cancel = context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := p.Delete(ctx, ids, provider.Resource{Kind: "container:cluster", ID: id, Owner: ownerA}); !errors.Is(err, gcp.ErrUnstable) {
		t.Errorf("Delete of a cluster whose groups never settle = %v, want ErrUnstable", err)
	}
	if slices.ContainsFunc(rec.Commands(), func(c string) bool { return strings.Contains(c, "clusters delete") }) {
		t.Errorf("the cluster was deleted with its groups unstable: %q", rec.Commands())
	}
}

// The drain's resize and readback are granted to both identities that
// tear a GKE worker cluster down: the reaper, whose cluster delete drains,
// and the managed cloud worker runs' CI identity, whose teardown drains.
func TestUnitTheDrainIsGrantedToTheReaperAndTheWorkerRuns(t *testing.T) {
	t.Parallel()
	drain := gcp.DrainPermissions()
	if len(drain) == 0 {
		t.Fatal("the drain declares no permission")
	}
	for _, perm := range drain {
		if !slices.Contains(gcp.RemoverPermissions()["container:cluster"], perm) {
			t.Errorf("the cluster's delete drains without declaring %s", perm)
		}
	}
	raw, err := repofiles.Read(t, workersIdentity)
	if err != nil {
		t.Fatal(err)
	}
	for _, perm := range drain {
		if !strings.Contains(string(raw), `"`+perm+`"`) {
			t.Errorf("%s does not grant %s", workersIdentity, perm)
		}
	}
}

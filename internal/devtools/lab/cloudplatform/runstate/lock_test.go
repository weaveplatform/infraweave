package runstate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

const (
	firstLockID  = "a1000000-0000-0000-0000-000000000001"
	secondLockID = "a1000000-0000-0000-0000-000000000002"
)

func TestUnitReleaseLockRequiresMatchingRootRevisionAndObject(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, selector, revision string
		lockPath                 string
		replaced, denied         bool
		want                     error
	}{
		{name: "existing lock", selector: "aws/cluster=" + firstLockID, revision: fixtureRevision},
		{name: "different nonce", selector: "aws/cluster=" + secondLockID, revision: fixtureRevision, want: ErrChanged},
		{name: "unrecorded root", selector: "aws/deployment=" + firstLockID, revision: fixtureRevision, want: ErrTeardown},
		{name: "wrong revision", selector: "aws/cluster=" + firstLockID, revision: "different", want: ErrTeardown},
		{name: "foreign lock metadata", selector: "aws/cluster=" + firstLockID, revision: fixtureRevision, lockPath: "state-fixture/standing/terraform.tfstate", want: ErrRecovery},
		{name: "unreadable lock", selector: "aws/cluster=" + firstLockID, revision: fixtureRevision, denied: true, want: ErrRecovery},
		{name: "replaced during delete", selector: "aws/cluster=" + firstLockID, revision: fixtureRevision, replaced: true, want: ErrChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, run, client := fixture(t)
			root, err := run.Root("aws", "cluster")
			if err != nil {
				t.Fatal(err)
			}
			key := root.stateKey() + lockSuffix
			putLock(client, root, firstLockID)
			if tc.lockPath != "" {
				client.values[key] = object{raw: lockJSON(firstLockID, tc.lockPath), tag: `"original"`}
			}
			if tc.replaced {
				client.beforeDelete = func(string) { putLock(client, root, secondLockID) }
			}
			if tc.denied {
				client.denyGet = key
			}
			ref, err := ParseLockRef(tc.selector)
			if err != nil {
				t.Fatal(err)
			}
			err = run.ReleaseLock(t.Context(), tc.revision, ref)
			if !errors.Is(err, tc.want) || err != nil && strings.Contains(err.Error(), "private fixture") {
				t.Fatalf("release lock = %v, want %v", err, tc.want)
			}
			if tc.want != nil {
				if _, present := client.values[key]; !present || len(client.deleted) != 0 {
					t.Fatal("release removed an unverified lock")
				}
				return
			}
			if err := run.ReleaseLock(t.Context(), tc.revision, ref); err != nil {
				t.Fatalf("retry after releasing the same lock: %v", err)
			}
			if !slices.Equal(client.deleted, []string{key}) {
				t.Fatalf("released objects = %v, want just %s", client.deleted, key)
			}
		})
	}
}

func TestUnitLockRecoveryLeavesUnselectedAndUnjournaledStateAlone(t *testing.T) {
	t.Parallel()
	_, run, client := fixture(t)
	root, err := run.Root("aws", "cluster")
	if err != nil {
		t.Fatal(err)
	}
	putLock(client, root, firstLockID)
	for _, input := range []string{"aws/../cluster=" + firstLockID, "external/cluster=" + firstLockID, "aws/cluster=unknown"} {
		if _, err := ParseLockRef(input); !errors.Is(err, ErrSettings) {
			t.Fatalf("accepted invalid lock reference %q: %v", input, err)
		}
	}
	none, err := ParseLockRef("")
	if err != nil {
		t.Fatal(err)
	}
	if err := run.ReleaseLock(t.Context(), fixtureRevision, none); err != nil || len(client.deleted) != 0 {
		t.Fatalf("default teardown touched the old lock: %v", err)
	}
	ref, err := ParseLockRef("aws/cluster=" + firstLockID)
	if err != nil {
		t.Fatal(err)
	}
	delete(client.values, run.prefix()+journal.File)
	if err := run.ReleaseLock(t.Context(), fixtureRevision, ref); !errors.Is(err, ErrTeardown) || len(client.deleted) != 0 {
		t.Fatalf("a missing journal let cleanup release the lock: %v", err)
	}
	delete(client.values, root.stateKey()+lockSuffix)
	if err := run.ReleaseLock(t.Context(), fixtureRevision, ref); err != nil {
		t.Fatalf("lock recovery did not recognize a retired run: %v", err)
	}
}

func TestUnitRetireReportsLockLeftByAnInterruptedPlan(t *testing.T) {
	t.Parallel()
	_, run, client := fixture(t)
	root, err := run.Root("aws", "cluster")
	if err != nil {
		t.Fatal(err)
	}
	putLock(client, root, firstLockID)
	err = run.Retire(t.Context(), func(context.Context, *journal.Deployment) error {
		t.Fatal("provider verification ran while Terraform held a lock")
		return nil
	}, nil)
	if !errors.Is(err, ErrTeardown) || !strings.Contains(err.Error(), "--unlock=aws/cluster="+firstLockID) {
		t.Fatalf("retire did not report the pending root lock: %v", err)
	}
}

func putLock(client *memoryS3, root Root, id string) {
	client.values[root.stateKey()+lockSuffix] = object{
		raw: lockJSON(id, root.run.store.settings.Bucket+"/"+root.stateKey()),
		tag: fmt.Sprintf("%q", id),
	}
}

func lockJSON(id, path string) []byte {
	return fmt.Appendf(nil, `{"ID":%q,"Path":%q,"Operation":"OperationTypeApply","Who":"private-runner"}`, id, path)
}

package runstate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
)

func TestUnitDestroyDistinguishesMissingStateAndLock(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, status, want string
		locked, failed     bool
	}{
		{name: "pending", status: "pending", want: "never-applied"},
		{name: "attempt without state", status: "applying", want: "unrecorded"},
		{name: "lock survives runner", status: "applying", locked: true, failed: true},
		{name: "applied state lost", status: "applied", failed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, run, client := fixture(t)
			root, err := run.Root("aws", "cluster")
			if err != nil {
				t.Fatal(err)
			}
			if tc.status != "pending" {
				if err := root.checkpoint(t.Context(), "pending", tc.status); err != nil {
					t.Fatal(err)
				}
			}
			if tc.locked {
				client.values[root.stateKey()+".tflock"] = object{tag: `"lock"`}
			}
			result, err := root.Destroy(t.Context(), nil, time.Minute)
			if tc.failed {
				if !errors.Is(err, ErrTeardown) || len(client.deleted) != 0 {
					t.Fatalf("unverified stage was removed: %v", err)
				}
				return
			}
			if err != nil || result.State != tc.want || !result.EmptyState {
				t.Fatalf("destroy = %+v, %v", result, err)
			}
		})
	}
}

func TestUnitDestroyRefusesUnjournaledCloudsAndRoots(t *testing.T) {
	t.Parallel()
	_, run, client := fixture(t)
	for _, tc := range [][2]string{{"google", "cluster"}, {"aws", "platform"}} {
		root, err := run.Root(tc[0], tc[1])
		if err != nil {
			t.Fatal(err)
		}
		client.values[root.stateKey()] = object{tag: `"unrelated"`}
		if _, err := root.Destroy(t.Context(), nil, time.Minute); !errors.Is(err, ErrRecovery) || len(client.deleted) != 0 {
			t.Fatalf("destroy accepted the unjournaled %s/%s root: %v", tc[0], tc[1], err)
		}
	}
}

func TestUnitHostCredentialSurvivesRunnerLossUntilVerifiedTeardown(t *testing.T) {
	t.Parallel()
	store, run, client := fixture(t)
	value, tag, err := run.LoadJournal(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	value.Platform = "aws"
	value.Clouds["aws"].Stages["platform"] = "destroyed"
	if _, err := run.PutJournal(t.Context(), value, tag); err != nil {
		t.Fatal(err)
	}
	root, err := run.Root("aws", "platform")
	if err != nil {
		t.Fatal(err)
	}
	want := HostCredential{ID: "fixture-operator", Secret: "fixture-operator-secret"}
	if err := root.PutHostCredential(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	resumed, err := store.Run(run.owner)
	if err != nil {
		t.Fatal(err)
	}
	root, err = resumed.Root("aws", "platform")
	if err != nil {
		t.Fatal(err)
	}
	if err := root.PutHostCredential(t.Context(), want); !errors.Is(err, ErrChanged) {
		t.Fatalf("another attempt overwrote the recovery credential: %v", err)
	}
	blocked := errors.New("provider reports resources remain")
	if err := resumed.Retire(t.Context(), func(context.Context, *journal.Deployment) error { return blocked }, nil); !errors.Is(err, blocked) {
		t.Fatalf("credential retirement skipped provider verification: %v", err)
	}
	if got, err := root.LoadHostCredential(t.Context()); err != nil || got != want {
		t.Fatalf("recovery credential missing or changed after interruption: %v", err)
	}
	if err := resumed.Retire(t.Context(), func(context.Context, *journal.Deployment) error { return nil }, nil); err != nil {
		t.Fatal(err)
	}
	if got := client.deleted; !slices.Equal(got, []string{root.prefix + hostCredentialFile, resumed.prefix() + journal.File}) {
		t.Fatalf("credential must be retired before the journal, got %v", got)
	}
}

func TestUnitRetirementRequiresReadbackAndResumesAfterAnInterruptedDelete(t *testing.T) {
	t.Parallel()
	store, run, client := fixture(t)
	root, err := run.Root("aws", "cluster")
	if err != nil {
		t.Fatal(err)
	}
	if err := root.checkpoint(t.Context(), "pending", "destroyed"); err != nil {
		t.Fatal(err)
	}
	inputKey := root.prefix + terraform.VariablesFile
	journalKey := run.prefix() + journal.File
	other := Prefix + journal.NewOwner() + "/" + journal.File
	client.values[other] = object{tag: `"other"`}
	client.values[root.stateKey()] = object{tag: `"state"`}
	client.values[inputKey] = object{tag: `"inputs"`}
	unknown := errors.New("provider readback unknown")
	if err := run.Retire(t.Context(), func(context.Context, *journal.Deployment) error { return unknown }, nil); !errors.Is(err, unknown) {
		t.Fatalf("expected failed provider readback: %v", err)
	}
	if got := len(client.deleted); got != 0 {
		t.Fatalf("retired %d objects without provider proof", got)
	}
	lockKey := root.stateKey() + ".tflock"
	client.values[lockKey] = object{tag: `"lock"`}
	if err := run.Retire(t.Context(), func(context.Context, *journal.Deployment) error {
		t.Fatal("provider verification ran while Terraform was locked")
		return nil
	}, nil); !errors.Is(err, ErrTeardown) {
		t.Fatalf("locked state should remain recoverable: %v", err)
	}
	delete(client.values, lockKey)
	client.rejectDelete = journalKey
	err = run.Retire(t.Context(), func(_ context.Context, j *journal.Deployment) error {
		if j.Owner != run.owner || j.Clouds["aws"].Stages["cluster"] != "destroyed" {
			return fmt.Errorf("unexpected journal")
		}
		return nil
	}, nil)
	if !errors.Is(err, ErrRecovery) || len(client.deleted) != 2 {
		t.Fatalf("expected both state objects and then a failed journal delete, got %v, %v", client.deleted, err)
	}
	resumed, err := store.Run(run.owner)
	if err != nil {
		t.Fatal(err)
	}
	client.rejectDelete = ""
	if err := resumed.Retire(t.Context(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := resumed.Retire(t.Context(), nil, nil); err != nil {
		t.Fatalf("retiring an already retired run failed: %v", err)
	}
	if slices.Contains(client.deleted, other) || client.deleted[len(client.deleted)-1] != journalKey {
		t.Fatalf("retirement touched another run or removed the journal early: %v", client.deleted)
	}
}

func TestUnitRetirementKeepsTheJournalWhenARecoveryObjectAppears(t *testing.T) {
	t.Parallel()
	store, run, client := fixture(t)
	root, err := run.Root("aws", "cluster")
	if err != nil {
		t.Fatal(err)
	}
	if err := root.checkpoint(t.Context(), "pending", "destroyed"); err != nil {
		t.Fatal(err)
	}
	journalKey := run.prefix() + journal.File
	stateKey := root.stateKey()
	inputsKey := root.prefix + terraform.VariablesFile
	client.values[stateKey] = object{tag: `"state"`}
	client.beforeDelete = func(key string) {
		if key == stateKey {
			client.values[inputsKey] = object{tag: `"inputs"`}
		}
	}
	if err := run.Retire(t.Context(), func(context.Context, *journal.Deployment) error { return nil }, nil); !errors.Is(err, ErrChanged) {
		t.Fatalf("expected retirement to detect a late recovery object: %v", err)
	}
	value, _, err := run.LoadJournal(t.Context())
	if err != nil || !value.TeardownVerified || !slices.Equal(client.deleted, []string{stateKey}) {
		t.Fatalf("retirement discarded its journal or verification prematurely: %v, %v", client.deleted, err)
	}
	resumed, err := store.Run(run.owner)
	if err != nil {
		t.Fatal(err)
	}
	client.beforeDelete = nil
	if err := resumed.Retire(t.Context(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(client.deleted, []string{stateKey, inputsKey, journalKey}) {
		t.Fatalf("resumed retirement did not remove the late object before the journal: %v", client.deleted)
	}
}

func TestUnitRetirementRequiresEveryRootAndADurableVerificationCheckpoint(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(*journal.Deployment)
		want   error
	}{
		{"no clouds", func(j *journal.Deployment) { j.Clouds = nil }, ErrTeardown},
		{"missing stage records", func(j *journal.Deployment) { j.Clouds["aws"].Stages = nil }, ErrTeardown},
		{"apply still pending confirmation", func(j *journal.Deployment) { j.Clouds["aws"].Stages["cluster"] = "applying" }, ErrTeardown},
		{"unknown root", func(j *journal.Deployment) { j.Clouds["aws"].Stages["../root"] = "destroyed" }, ErrSettings},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, run, client := fixture(t)
			value, tag, err := run.LoadJournal(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			tc.change(value)
			if _, err := run.PutJournal(t.Context(), value, tag); err != nil {
				t.Fatal(err)
			}
			if err := run.Retire(t.Context(), func(context.Context, *journal.Deployment) error {
				t.Fatal("provider readback started without all root records")
				return nil
			}, nil); !errors.Is(err, tc.want) || len(client.deleted) != 0 {
				t.Fatalf("teardown changed an unsettled run: %v", err)
			}
		})
	}
	t.Run("verification checkpoint unavailable", func(t *testing.T) {
		t.Parallel()
		_, run, client := fixture(t)
		root, err := run.Root("aws", "cluster")
		if err != nil {
			t.Fatal(err)
		}
		if err := root.checkpoint(t.Context(), "pending", "destroyed"); err != nil {
			t.Fatal(err)
		}
		client.values[root.stateKey()] = object{tag: `"state"`}
		if err := run.Retire(t.Context(), nil, nil); !errors.Is(err, ErrTeardown) {
			t.Fatalf("retired a run without provider readback: %v", err)
		}
		client.reject = run.prefix() + journal.File
		if err := run.Retire(t.Context(), func(context.Context, *journal.Deployment) error { return nil }, nil); !errors.Is(err, ErrRecovery) || len(client.deleted) != 0 {
			t.Fatalf("retirement deleted recovery data before saving provider proof: %v", err)
		}
		value, _, err := run.LoadJournal(t.Context())
		if err != nil || value.TeardownVerified {
			t.Fatalf("the journal should still require verification: %v", err)
		}
	})
}

func TestUnitRetirementRequiresACompleteTaggedListing(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"truncated page", "foreign key", "ambiguous tag", "replaced journal", "unrecognized key"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, run, client := fixture(t)
			key := run.prefix() + journal.File
			record := types.Object{Key: aws.String(key), ETag: aws.String(client.values[key].tag)}
			other := types.Object{Key: aws.String(run.prefix() + "unknown"), ETag: aws.String(`"tag"`)}
			page := &s3.ListObjectsV2Output{Contents: []types.Object{record}}
			want := ErrRecovery
			switch name {
			case "truncated page":
				page.IsTruncated = aws.Bool(true)
			case "foreign key":
				other.Key = aws.String("unrelated/" + key)
				page.Contents = append(page.Contents, other)
			case "ambiguous tag":
				page.Contents[0].ETag = aws.String("*")
			case "replaced journal":
				page.Contents[0].ETag = aws.String(`"different"`)
				want = ErrChanged
			case "unrecognized key":
				page.Contents = append(page.Contents, other)
				want = ErrTeardown
			}
			client.listOverride = page
			err := run.Retire(t.Context(), func(context.Context, *journal.Deployment) error {
				t.Fatal("started provider readback with uncertain state")
				return nil
			}, nil)
			if !errors.Is(err, want) || len(client.deleted) != 0 {
				t.Fatalf("retirement did not protect recovery objects: %v", err)
			}
		})
	}
}

func TestUnitRecoveryRequiresAnAuthenticatedListingWhenJournalReadIsDenied(t *testing.T) {
	t.Parallel()
	_, run, client := fixture(t)
	client.denyGet = run.prefix() + journal.File
	if _, _, err := run.LoadJournal(t.Context()); !errors.Is(err, ErrRecovery) || strings.Contains(err.Error(), "private fixture") {
		t.Fatalf("denied read of an existing journal did not report a redacted recovery failure: %v", err)
	}
	delete(client.values, run.prefix()+journal.File)
	root, err := run.Root("aws", "cluster")
	if err != nil {
		t.Fatal(err)
	}
	client.values[root.stateKey()] = object{tag: `"state"`}
	if _, _, err := run.LoadJournal(t.Context()); !errors.Is(err, ErrMissing) {
		t.Fatalf("authenticated listing did not establish the journal's absence: %v", err)
	}
	if err := run.Retire(t.Context(), nil, nil); !errors.Is(err, ErrTeardown) || len(client.deleted) != 0 {
		t.Fatalf("missing journal let teardown abandon or delete live state: %v", err)
	}
}

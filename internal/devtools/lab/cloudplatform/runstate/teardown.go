package runstate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
)

// ErrTeardown indicates that there is no proof that teardown is complete.
var ErrTeardown = errors.New("cloud run teardown is incomplete")

// Destroy restores an attempted stage and destroys only the original run's
// resources. Its result covers Terraform state. Provider readback is still
// required, including when an interrupted apply left no state object.
func (r Root) Destroy(ctx context.Context, stage *terraform.Stage, bound time.Duration) (terraform.Destroyed, error) {
	j, _, err := r.run.LoadJournal(ctx)
	if err != nil {
		return terraform.Destroyed{}, err
	}
	if j.Clouds[r.cloud] == nil {
		return terraform.Destroyed{}, fmt.Errorf("%w: no entry for %s", ErrRecovery, r.cloud)
	}
	status := j.Clouds[r.cloud].Stages[r.name]
	switch status {
	case "pending":
		return terraform.Destroyed{State: "never-applied", EmptyState: true}, nil
	case "destroyed":
		return terraform.Destroyed{State: "destroyed", EmptyState: true}, nil
	case "applying", "applied", "unrecorded":
		return r.destroyAttempt(ctx, stage, bound, status)
	default:
		return terraform.Destroyed{}, fmt.Errorf("%w: invalid status for %s %s", ErrRecovery, r.cloud, r.name)
	}
}

func (r Root) destroyAttempt(ctx context.Context, stage *terraform.Stage, bound time.Duration, before string) (terraform.Destroyed, error) {
	state, err := r.run.store.list(ctx, r.stateKey())
	if err != nil {
		return terraform.Destroyed{}, err
	}
	if _, locked := state[r.stateKey()+lockSuffix]; locked {
		return terraform.Destroyed{}, r.run.locked(ctx, r.stateKey())
	}
	if _, present := state[r.stateKey()]; !present {
		if before == "applied" {
			return terraform.Destroyed{}, fmt.Errorf("%w: state is missing for applied %s %s", ErrTeardown, r.cloud, r.name)
		}
		result := terraform.Destroyed{State: "unrecorded", EmptyState: true}
		if before == result.State {
			return result, nil
		}
		return result, r.checkpoint(ctx, before, result.State)
	}
	if err := r.Restore(ctx, stage); err != nil {
		return terraform.Destroyed{}, err
	}
	result, err := stage.Destroy(ctx, r.run.owner, bound)
	if err != nil {
		return result, fmt.Errorf("destroy %s %s: %w", r.cloud, r.name, err)
	}
	if !result.EmptyState {
		return result, fmt.Errorf("%w: state still contains resources for %s %s", ErrTeardown, r.cloud, r.name)
	}
	return result, r.checkpoint(ctx, before, "destroyed")
}

// Retire removes the current recovery objects after every root is down and
// verify confirms provider readback. It checkpoints the proof before publish
// writes it locally, and retires the journal last so a retry can finish the work.
func (r Run) Retire(ctx context.Context, verify func(context.Context, *journal.Deployment) error, publish func(*journal.Deployment) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, tag, err := r.LoadJournal(ctx)
	if errors.Is(err, ErrMissing) {
		return r.requireEmpty(ctx)
	}
	if err != nil {
		return err
	}
	allowed, err := r.retireable(j)
	if err != nil {
		return err
	}
	if !j.TeardownVerified {
		if verify == nil {
			return fmt.Errorf("%w: provider readback is required", ErrTeardown)
		}
		if _, err := r.objectsForRetirement(ctx, allowed, tag); err != nil {
			return err
		}
		if err := verify(ctx, j); err != nil {
			return fmt.Errorf("%w: %w", ErrTeardown, err)
		}
		j.TeardownVerified = true
		tag, err = r.PutJournal(ctx, j, tag)
		if err != nil {
			return err
		}
	}
	if publish != nil {
		if err := publish(j); err != nil {
			return fmt.Errorf("%w: publish provider readback: %w", ErrTeardown, err)
		}
	}
	return r.retireObjects(ctx, allowed, tag)
}

func (r Run) retireable(j *journal.Deployment) (map[string]bool, error) {
	if len(j.Clouds) == 0 {
		return nil, fmt.Errorf("%w: no clouds in the journal", ErrTeardown)
	}
	allowed := map[string]bool{r.prefix() + journal.File: true}
	for name, cloud := range j.Clouds {
		if cloud == nil || len(cloud.Stages) == 0 {
			return nil, fmt.Errorf("%w: missing stage records for %s", ErrTeardown, name)
		}
		for stage, status := range cloud.Stages {
			if status != "pending" && status != "destroyed" && status != "unrecorded" {
				return nil, fmt.Errorf("%w: %s %s is %s", ErrTeardown, name, stage, status)
			}
			root, err := r.Root(name, stage)
			if err != nil {
				return nil, err
			}
			allowed[root.stateKey()] = true
			allowed[root.prefix+terraform.VariablesFile] = true
			if name == j.Platform && stage == "platform" {
				allowed[root.prefix+hostCredentialFile] = true
			}
		}
	}
	return allowed, nil
}

func (r Run) objectsForRetirement(ctx context.Context, allowed map[string]bool, tag string) (map[string]string, error) {
	objects, err := r.store.list(ctx, r.prefix())
	if err != nil {
		return nil, err
	}
	if objects[r.prefix()+journal.File] != tag {
		return nil, fmt.Errorf("%w: the deployment journal changed during teardown", ErrChanged)
	}
	for key := range objects {
		if !allowed[key] {
			if stateKey, ok := strings.CutSuffix(key, lockSuffix); ok && allowed[stateKey] && strings.HasSuffix(stateKey, "/"+terraform.StateFile) {
				return nil, r.locked(ctx, stateKey)
			}
			return nil, fmt.Errorf("%w: a lockfile or an unexpected object remains in the run prefix", ErrTeardown)
		}
	}
	return objects, nil
}

func (r Run) retireObjects(ctx context.Context, allowed map[string]bool, tag string) error {
	objects, err := r.objectsForRetirement(ctx, allowed, tag)
	if err != nil {
		return err
	}
	journalKey := r.prefix() + journal.File
	for key, currentTag := range objects {
		if key == journalKey {
			continue
		}
		if err := r.store.remove(ctx, key, currentTag); err != nil {
			return err
		}
	}
	remaining, err := r.objectsForRetirement(ctx, allowed, tag)
	if err != nil {
		return err
	}
	if len(remaining) != 1 {
		return fmt.Errorf("%w: recovery objects appeared during retirement", ErrChanged)
	}
	if err := r.store.remove(ctx, journalKey, tag); err != nil {
		return err
	}
	return r.requireEmpty(ctx)
}

func (r Run) requireEmpty(ctx context.Context) error {
	remaining, err := r.store.list(ctx, r.prefix())
	if err != nil {
		return err
	}
	if len(remaining) != 0 {
		return fmt.Errorf("%w: recovery objects remain", ErrTeardown)
	}
	return nil
}

func (s Store) list(ctx context.Context, prefix string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	page, err := s.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(s.settings.Bucket), Prefix: aws.String(prefix)})
	if err != nil {
		return nil, stateError(ctx, "list", err)
	}
	if page == nil || aws.ToBool(page.IsTruncated) {
		return nil, fmt.Errorf("%w: could not list the complete run prefix", ErrRecovery)
	}
	objects := make(map[string]string, len(page.Contents))
	for _, item := range page.Contents {
		key, tag := aws.ToString(item.Key), aws.ToString(item.ETag)
		if !strings.HasPrefix(key, prefix) || tag == "" || tag == "*" {
			return nil, fmt.Errorf("%w: the state bucket returned an invalid object", ErrRecovery)
		}
		objects[key] = tag
	}
	return objects, nil
}

func (s Store) remove(ctx context.Context, key, tag string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.settings.Bucket), Key: aws.String(key), IfMatch: aws.String(tag)})
	if err != nil {
		return stateError(ctx, "retire", err)
	}
	return nil
}

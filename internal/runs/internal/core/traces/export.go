package traces

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/blobs"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/logs"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/report"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// jaegerName is the name of the file among the run's observability objects,
// stored under the state the run ended in.
const jaegerName = "trace.jaeger.json"

func jaegerKey(run lifecycle.Run) string {
	return kernel.RunObjectKey(run.Account, run.ID, run.State, run.Version, jaegerName)
}

// retryAfter is how long an export waits for an earlier attempt's object to
// be removed before writing its own.
const retryAfter = time.Minute

// JaegerFile answers where run's spans, as complete as status says, download
// from as a Jaeger file: a URL once Export wrote it, Ongoing until then, and
// Expired when no spans were recorded, retention removed the file or a
// caller deleted the run's logs, which Deleted reports. It is nil for a run
// that ended without reaching a worker. The route has decided SPACE_READ on
// the run's space.
func (s *Service) JaegerFile(ctx context.Context, run lifecycle.Run, status read.TraceStatus) (*logs.Download, error) {
	switch {
	case status == read.TracesNotEligible:
		return nil, nil //nolint:nilnil // the run has no trace
	case run.LogsDeletedAt != nil:
		return &logs.Download{Expired: true, Deleted: true}, nil
	case !run.State.Terminal():
		return &logs.Download{Ongoing: true}, nil
	}
	signed, err := s.d.Objects.SignGet(ctx, objectstore.RunObservability, jaegerKey(run))
	switch {
	case err == nil:
		return &logs.Download{URL: signed.URL}, nil
	case !errors.Is(err, objectstore.ErrNotFound):
		return nil, err //nolint:wrapcheck // blobs names the object
	}
	pending := status == read.TracesAvailable
	return &logs.Download{Ongoing: pending, Expired: !pending}, nil
}

// Export is lifecycle.ExportTraceKind's handler. It writes the spans of the
// job's run as a Jaeger file, then records and commits the file and
// completes the job in one transaction that locks the run, so a deletion of
// the run's logs finds the file or keeps it from being committed. A run that
// is gone, has no spans or whose logs were deleted ends the job with nothing
// stored. A key that holds an earlier attempt's object is cleared for a later
// attempt, unless that attempt committed it.
func (s *Service) Export(ctx context.Context, j queue.Job) error {
	var in lifecycle.ExportTrace
	if err := json.Unmarshal(j.Payload, &in); err != nil {
		//nolint:wrapcheck // marks it
		return queue.Permanent(fmt.Errorf("runs: %s %d: %w", j.Kind, j.ID, err))
	}
	run, err := s.d.Store.Get(ctx, kernel.AccountID{ULID: j.Account}, in.Run)
	if errors.Is(err, read.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	spans, release, err := s.load(ctx, run.Account, run.ID)
	if err != nil {
		return err
	}
	defer release()
	if len(spans) == 0 {
		return nil
	}
	key := jaegerKey(run)
	file, err := s.put(ctx, run, spans)
	written := err == nil
	if err != nil && !errors.Is(err, blobs.ErrKeyInUse) {
		return err
	}
	retry := false
	err = tx.Do(ctx, s.d.DB, tx.Options{}, func(ctx context.Context) error {
		retry = false
		locked, err := s.d.Store.Lock(ctx, run.Account, run.ID)
		gone := errors.Is(err, lifecycle.ErrNotFound) || err == nil && locked.LogsDeletedAt != nil
		switch {
		case err != nil && !gone:
			return err //nolint:wrapcheck // the store names the read
		case gone:
			if err := s.d.Objects.Delete(ctx, objectstore.RunObservability, key); err != nil {
				return err //nolint:wrapcheck // blobs names the object
			}
			return s.d.Jobs.CompleteTx(ctx, j) //nolint:wrapcheck // the queue names the job
		case !written:
			// The run's lock orders this check after another attempt's commit.
			live, err := s.d.Objects.Live(ctx, objectstore.RunObservability, key)
			if err != nil {
				return err //nolint:wrapcheck // blobs names the object
			}
			if live {
				return s.d.Jobs.CompleteTx(ctx, j) //nolint:wrapcheck // the queue names the job
			}
			retry = true
			return s.d.Objects.Delete(ctx, objectstore.RunObservability, key) //nolint:wrapcheck // as above
		}
		if err := s.d.Objects.Commit(ctx, objectstore.RunObservability, key); err != nil {
			return err //nolint:wrapcheck // as above
		}
		if err := s.d.Store.Record(ctx, run, file); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.d.Jobs.CompleteTx(ctx, j) //nolint:wrapcheck // the queue names the job
	})
	if err == nil && retry {
		return queue.Snooze(retryAfter) //nolint:wrapcheck // marks it
	}
	return err //nolint:wrapcheck // each step names itself
}

// put writes run's spans as a Jaeger file, encoding them twice, since
// the store takes an object's size before its bytes.
func (s *Service) put(ctx context.Context, run lifecycle.Run, spans []held) (report.Artifact, error) {
	key, sum, size := jaegerKey(run), sha256.New(), counter(0)
	_ = writeJaeger(io.MultiWriter(sum, &size), spans) // neither writer fails
	r, w := io.Pipe()
	go func() { _ = w.CloseWithError(writeJaeger(w, spans)) }()
	_, err := s.d.Objects.Put(ctx, objectstore.RunObservability, key, r, int64(size))
	// A store that stops reading must not leave the encoder blocked.
	_ = r.Close()
	return report.Artifact{
		Version: run.Version, Kind: workersapi.UploadObservability, Name: jaegerName,
		Key: key, Size: int64(size), SHA256: [sha256.Size]byte(sum.Sum(nil)),
	}, err //nolint:wrapcheck // blobs names the object
}

// counter counts the bytes written to it.
type counter int64

func (c *counter) Write(p []byte) (int, error) {
	*c += counter(len(p))
	return len(p), nil
}

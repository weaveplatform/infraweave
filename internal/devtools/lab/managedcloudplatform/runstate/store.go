package runstate

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// Prefix is the one prefix a store reads, writes and deletes below: the
// run-state role is admitted to nothing else in the state bucket.
const Prefix = "runs/"

// The objects a store keeps below a run's runs/<owner>/: the journal, the
// preflight probe, and in each stage's own prefix its variables and, on
// the local backend, its state or, for an apply that left no state file,
// NoStateObject.
const (
	JournalObject = "journal.json"
	ProbeObject   = "preflight"
	NoStateObject = "no-state"
)

// BackendFile is the private file the S3 store writes in a stage's
// directory and hands Terraform as its -backend-config.
const BackendFile = "backend.s3.tfbackend"

// BackendType is the backend block a run root declares for the S3
// store's configuration, which every non-nil Backend is. A root on a
// directory store declares backend "local".
const BackendType = "s3"

var (
	// ErrKey is returned for a key outside runs/<owner>/: a store never
	// reads, writes or deletes anything else.
	ErrKey = errors.New("the run-state key is not below runs/<owner>/")
	// ErrURI is returned for a run-state URI that is neither s3://<bucket>
	// nor file:///<absolute directory>, or whose role or region is
	// malformed.
	ErrURI = errors.New("invalid run-state URI")
	// ErrProbe is returned for a probe whose object did not read back as
	// it was written.
	ErrProbe = errors.New("the run-state probe did not read back as written")
)

// Store keeps a managed cloud platform run's journal, each stage's
// variables and, for a stage on the local backend, its state, below
// runs/<owner>/, so a fresh process can rebuild the run's directory.
type Store interface {
	// Backend is the -backend-config of the stage whose files are below
	// key, writing any file it names in the stage's directory: nil is the
	// local backend, whose state file the store then keeps a copy of, and
	// any other is a backend of BackendType.
	Backend(key, directory string) ([]string, error)
	// Put writes data at key.
	Put(ctx context.Context, key string, data []byte) error
	// Get reads key; found is false for a key the store does not hold.
	Get(ctx context.Context, key string) (data []byte, found bool, err error)
	// Owners are the owners the store holds anything for, sorted.
	Owners(ctx context.Context) ([]string, error)
	// Delete removes everything below runs/<owner>/, Terraform's lock
	// files included.
	Delete(ctx context.Context, owner string) error
	// Probe writes, reads back and deletes runs/<owner>/preflight.
	Probe(ctx context.Context, owner string) error
}

// OwnerKey is the prefix of owner's objects, runs/<owner>.
func OwnerKey(owner string) string { return Prefix + owner }

// JournalKey is the key of owner's journal.
func JournalKey(owner string) string { return path.Join(OwnerKey(owner), JournalObject) }

// StagePath is where a stage of role, on cloud, keeps its files, as
// slash-separated path elements below the run directory and below
// runs/<owner>/: hosting for the hosting deployment, runner-services for
// the runner's services, <cloud>/cluster and <cloud>/pool-deployment for a
// worker pool cloud's stages, and <cloud>/<role> for any other role. The
// hosting deployment and the runner's services belong to no cloud, so
// their cloud is ignored.
func StagePath(cloud, role string) string {
	switch capabilityprofile.RootRole(role) {
	case capabilityprofile.RootHostingDeployment:
		return "hosting"
	case capabilityprofile.RootRunnerServices:
		return role
	case capabilityprofile.RootWorkerCluster:
		return path.Join(cloud, "cluster")
	case capabilityprofile.RootWorkerPoolDeployment:
		return path.Join(cloud, "pool-deployment")
	}
	return path.Join(cloud, role)
}

// StageKey is the prefix of a stage's objects, runs/<owner>/<StagePath>.
func StageKey(owner, cloud, role string) string {
	return path.Join(OwnerKey(owner), StagePath(cloud, role))
}

// checkKey refuses a key that is not runs/<owner>/<path>, with a valid
// owner, in clean slash-separated form, so no key can name an object
// outside its owner's prefix.
func checkKey(key string) error {
	rest, ok := strings.CutPrefix(key, Prefix)
	owner, below, cut := strings.Cut(rest, "/")
	if !ok || !cut || below == "" || path.Clean(key) != key || strings.ContainsAny(key, `\:`) ||
		journal.CheckOwner(owner) != nil {
		return fmt.Errorf("%w: %q", ErrKey, key)
	}
	return nil
}

// Open opens the store uri names: s3://<bucket> is the S3 store in region,
// reached with the credentials environ carries and, when role is set,
// through that role; file:///<absolute directory> is the directory store,
// which ignores role and region. No bucket has a default: uri is
// required.
func Open(ctx context.Context, uri, role, region string, environ []string) (Store, error) {
	l, err := parse(uri)
	if err != nil {
		return nil, err
	}
	if l.directory != "" {
		return Directory(l.directory), nil
	}
	if err := checkS3(role, region); err != nil {
		return nil, err
	}
	return openS3(ctx, l.bucket, role, region, environ)
}

// CheckURI refuses what Open refuses without opening anything: a
// malformed URI, role or region.
func CheckURI(uri, role, region string) error {
	l, err := parse(uri)
	if err != nil || l.directory != "" {
		return err
	}
	return checkS3(role, region)
}

// location is a parsed run-state URI: a bucket or a directory.
type location struct{ bucket, directory string }

var (
	// bucketName is the form of an S3 bucket name.
	bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	// roleARN is the form of an IAM role's ARN.
	roleARN = regexp.MustCompile(`^arn:aws[a-z-]*:iam::[0-9]{12}:role/[A-Za-z0-9+=,.@_/-]{1,512}$`)
	// regionName is the form of an AWS region.
	regionName = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)
	// driveLetter starts the path of a file URI on Windows, file:///C:/dir.
	driveLetter = regexp.MustCompile(`^/[A-Za-z]:/`)
)

func parse(uri string) (location, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return location{}, fmt.Errorf("%w: %w", ErrURI, err)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return location{}, fmt.Errorf("%w: %q carries more than a bucket or a directory", ErrURI, uri)
	}
	switch u.Scheme {
	case "s3":
		if !bucketName.MatchString(u.Host) || (u.Path != "" && u.Path != "/") {
			return location{}, fmt.Errorf("%w: %q is not s3://<bucket>", ErrURI, uri)
		}
		return location{bucket: u.Host}, nil
	case "file":
		p := u.Path
		if driveLetter.MatchString(p) {
			p = p[1:]
		}
		dir := filepath.FromSlash(p)
		if u.Host != "" || !filepath.IsAbs(dir) {
			return location{}, fmt.Errorf("%w: %q is not file:///<absolute directory>", ErrURI, uri)
		}
		return location{directory: filepath.Clean(dir)}, nil
	}
	return location{}, fmt.Errorf("%w: %q is neither s3://<bucket> nor file:///<absolute directory>", ErrURI, uri)
}

func checkS3(role, region string) error {
	if role != "" && !roleARN.MatchString(role) {
		return fmt.Errorf("%w: the role %q is not an IAM role ARN", ErrURI, role)
	}
	if !regionName.MatchString(region) {
		return fmt.Errorf("%w: the region %q is not an AWS region", ErrURI, region)
	}
	return nil
}

// probe writes a random value at owner's probe key through s, reads it
// back and removes it with remove.
func probe(ctx context.Context, s Store, owner string, remove func(ctx context.Context, key string) error) error {
	if err := journal.CheckOwner(owner); err != nil {
		return fmt.Errorf("run-state probe: %w", err)
	}
	key := path.Join(OwnerKey(owner), ProbeObject)
	b := make([]byte, 16)
	// crypto/rand.Read never returns an error.
	_, _ = rand.Read(b)
	want := []byte(hex.EncodeToString(b) + "\n")
	if err := s.Put(ctx, key, want); err != nil {
		return fmt.Errorf("run-state probe: %w", err)
	}
	got, found, err := s.Get(ctx, key)
	if err == nil && (!found || !bytes.Equal(got, want)) {
		err = fmt.Errorf("%w: %s", ErrProbe, key)
	}
	return errors.Join(err, remove(ctx, key))
}

package runstate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
)

// sessionName names the store's sessions in CloudTrail.
const sessionName = "infraweave-lab-run-state"

// The variables of environ the S3 store reads its credentials and
// endpoints from, as the AWS SDKs and Terraform's S3 backend read them.
const (
	envAccessKey   = "AWS_ACCESS_KEY_ID"
	envSecretKey   = "AWS_SECRET_ACCESS_KEY" //nolint:gosec // the variable's name, not a credential
	envSession     = "AWS_SESSION_TOKEN"     //nolint:gosec // the variable's name, not a credential
	envProfile     = "AWS_PROFILE"
	envConfig      = "AWS_CONFIG_FILE"
	envCredentials = "AWS_SHARED_CREDENTIALS_FILE" //nolint:gosec // the variable's name, not a credential
	envRole        = "AWS_ROLE_ARN"
	envTokenFile   = "AWS_WEB_IDENTITY_TOKEN_FILE" //nolint:gosec // the variable's name, not a credential
	envSessionName = "AWS_ROLE_SESSION_NAME"
	envS3Endpoint  = "AWS_ENDPOINT_URL_S3"
	envSTSEndpoint = "AWS_ENDPOINT_URL_STS"
)

// s3Store is the store in an S3 bucket.
type s3Store struct {
	client               *s3.Client
	bucket, role, region string
}

// lookup is environ's value of name; a later entry wins, as in exec.
func lookup(environ []string, name string) string {
	value := ""
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			value = v
		}
	}
	return value
}

// openS3 returns the store in bucket. Its credentials are those environ
// carries, the environment every provider's Environment shaped: a web
// identity token file with its role, which the store re-reads at each
// renewal, static keys, or the named profile. With role set it assumes
// that role from them, as Terraform's backend does with assume_role.
func openS3(ctx context.Context, bucket, role, region string, environ []string) (*s3Store, error) {
	loads := []func(*config.LoadOptions) error{config.WithRegion(region)}
	if profile := lookup(environ, envProfile); profile != "" {
		loads = append(loads, config.WithSharedConfigProfile(profile))
	}
	if file := lookup(environ, envConfig); file != "" {
		loads = append(loads, config.WithSharedConfigFiles([]string{file}))
	}
	if file := lookup(environ, envCredentials); file != "" {
		loads = append(loads, config.WithSharedCredentialsFiles([]string{file}))
	}
	webRole, tokenFile := lookup(environ, envRole), lookup(environ, envTokenFile)
	if id, secret := lookup(environ, envAccessKey), lookup(environ, envSecretKey); (webRole == "" || tokenFile == "") && id != "" && secret != "" {
		loads = append(loads, config.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(id, secret, lookup(environ, envSession))))
	}
	cfg, err := config.LoadDefaultConfig(ctx, loads...)
	if err != nil {
		return nil, fmt.Errorf("run state: the AWS configuration: %w", err)
	}
	stsEndpoint := lookup(environ, envSTSEndpoint)
	stsClient := func(c aws.Config) *sts.Client {
		return sts.NewFromConfig(c, func(o *sts.Options) {
			if stsEndpoint != "" {
				o.BaseEndpoint = aws.String(stsEndpoint)
			}
		})
	}
	if webRole != "" && tokenFile != "" {
		session := lookup(environ, envSessionName)
		if session == "" {
			session = sessionName
		}
		cfg.Credentials = aws.NewCredentialsCache(stscreds.NewWebIdentityRoleProvider(
			stsClient(cfg), webRole, stscreds.IdentityTokenFile(tokenFile),
			func(o *stscreds.WebIdentityRoleOptions) { o.RoleSessionName = session }))
	}
	if role != "" {
		cfg.Credentials = aws.NewCredentialsCache(stscreds.NewAssumeRoleProvider(
			stsClient(cfg), role, func(o *stscreds.AssumeRoleOptions) { o.RoleSessionName = sessionName }))
	}
	s3Endpoint := lookup(environ, envS3Endpoint)
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.DisableLogOutputChecksumValidationSkipped = true
		if s3Endpoint != "" {
			o.BaseEndpoint = aws.String(s3Endpoint)
			o.UsePathStyle = true
		}
	})
	return &s3Store{client: client, bucket: bucket, role: role, region: region}, nil
}

// Backend writes the stage's S3 backend configuration as BackendFile in
// directory, readable by its owner alone, and returns its path: the state
// at key/terraform.tfstate, encrypted, locked by Terraform's lock file
// beside it, and reached through the store's role when one is set.
func (s *s3Store) Backend(key, directory string) ([]string, error) {
	if err := checkKey(key); err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "bucket       = %q\n", s.bucket)
	fmt.Fprintf(&b, "key          = %q\n", path.Join(key, terraform.StateFile))
	fmt.Fprintf(&b, "region       = %q\n", s.region)
	b.WriteString("encrypt      = true\n")
	b.WriteString("use_lockfile = true\n")
	if s.role != "" {
		fmt.Fprintf(&b, "assume_role  = { role_arn = %q }\n", s.role)
	}
	file := filepath.Join(directory, BackendFile)
	if err := evidence.WritePrivate(file, []byte(b.String())); err != nil {
		return nil, fmt.Errorf("run state: the backend configuration: %w", err)
	}
	return []string{file}, nil
}

// Put writes data at key, encrypted at rest.
func (s *s3Store) Put(ctx context.Context, key string, data []byte) error {
	if err := checkKey(key); err != nil {
		return err
	}
	if _, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key), Body: bytes.NewReader(data),
		ServerSideEncryption: s3types.ServerSideEncryptionAes256,
	}); err != nil {
		return fmt.Errorf("run state: put %s: %w", key, err)
	}
	return nil
}

// Get reads key; an object S3 does not hold is not found.
func (s *s3Store) Get(ctx context.Context, key string) ([]byte, bool, error) {
	if err := checkKey(key); err != nil {
		return nil, false, err
	}
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	var missing *s3types.NoSuchKey
	if errors.As(err, &missing) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("run state: get %s: %w", key, err)
	}
	defer func() { _ = out.Body.Close() }()
	data, err := io.ReadAll(out.Body)
	if err != nil {
		return nil, false, fmt.Errorf("run state: get %s: %w", key, err)
	}
	return data, true, nil
}

// Owners lists runs/ one level deep and returns the prefixes named as
// owners are.
func (s *s3Store) Owners(ctx context.Context) ([]string, error) {
	owners := []string{}
	pages := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(s.bucket), Prefix: aws.String(Prefix), Delimiter: aws.String("/"),
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("run state: list %s: %w", Prefix, err)
		}
		for _, p := range page.CommonPrefixes {
			owner := strings.TrimSuffix(strings.TrimPrefix(aws.ToString(p.Prefix), Prefix), "/")
			if journal.CheckOwner(owner) == nil {
				owners = append(owners, owner)
			}
		}
	}
	slices.Sort(owners)
	return owners, nil
}

// Delete lists everything below runs/<owner>/, Terraform's .tflock
// objects included, and deletes it a listing page at a time. A key the
// listing returns outside that prefix is refused rather than deleted.
func (s *s3Store) Delete(ctx context.Context, owner string) error {
	if err := journal.CheckOwner(owner); err != nil {
		return fmt.Errorf("run state: %w", err)
	}
	prefix := OwnerKey(owner) + "/"
	pages := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{Bucket: aws.String(s.bucket), Prefix: aws.String(prefix)})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("run state: list %s: %w", prefix, err)
		}
		objects := make([]s3types.ObjectIdentifier, 0, len(page.Contents))
		for _, o := range page.Contents {
			key := aws.ToString(o.Key)
			if !strings.HasPrefix(key, prefix) || checkKey(key) != nil {
				return fmt.Errorf("%w: the listing of %s returned %q", ErrKey, prefix, key)
			}
			objects = append(objects, s3types.ObjectIdentifier{Key: aws.String(key)})
		}
		if len(objects) == 0 {
			continue
		}
		out, err := s.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(s.bucket), Delete: &s3types.Delete{Objects: objects, Quiet: aws.Bool(true)},
		})
		if err != nil {
			return fmt.Errorf("run state: delete %s: %w", prefix, err)
		}
		if len(out.Errors) > 0 {
			e := out.Errors[0]
			return fmt.Errorf("%w: %s: %s %s", ErrUndeleted, aws.ToString(e.Key), aws.ToString(e.Code), aws.ToString(e.Message))
		}
	}
	return nil
}

// ErrUndeleted is returned when S3 reports an object of a Delete it did
// not delete.
var ErrUndeleted = errors.New("run state: S3 did not delete an object")

// Probe writes, reads back and deletes runs/<owner>/preflight.
func (s *s3Store) Probe(ctx context.Context, owner string) error {
	return probe(ctx, s, owner, func(ctx context.Context, key string) error {
		if _, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)}); err != nil {
			return fmt.Errorf("run state: delete %s: %w", key, err)
		}
		return nil
	})
}

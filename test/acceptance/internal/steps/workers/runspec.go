package workers

import (
	"bytes"
	"crypto/ecdsa"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/platform/seal"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// assigned checks that the last answer, a poll's, assigns the run kept as
// run, and keeps its run token as token, for a step to send with.
func (w *workerSteps) assigned(run, token string) error {
	var poll wire.PollResult
	r := w.w.Last()
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &poll) != nil ||
		poll.Assignment == nil {
		return fmt.Errorf("%w: answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	if poll.Assignment.Run != w.w.IDs[run] || poll.Assignment.RunToken == "" {
		return fmt.Errorf("%w: assigned %+v, want the run %s", harness.ErrStep, *poll.Assignment,
			w.w.IDs[run])
	}
	w.w.Tokens[token] = poll.Assignment.RunToken
	return nil
}

// spec is the last answer, a run's specification.
func (w *workerSteps) spec() (wire.RunSpec, error) {
	var s wire.RunSpec
	r := w.w.Last()
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &s) != nil {
		return s, fmt.Errorf("%w: answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return s, nil
}

// account checks that the last answer, a run's specification, names the
// run kept as run and its account, the accountAdmin account, and keeps the
// account's ID as name, for a step that builds the key of an object the
// run stores as a runner does.
func (w *workerSteps) account(run, name string) error {
	s, err := w.spec()
	if err != nil {
		return err
	}
	if s.Run.Id != w.w.IDs[run] || s.Run.Account != harness.AccountAdmin.Account {
		return fmt.Errorf("%w: the specification names the run %s of the account %q, want %s of %s",
			harness.ErrStep, s.Run.Id, s.Run.Account, w.w.IDs[run], harness.AccountAdmin.Account)
	}
	w.w.IDs[name] = s.Run.Account
	return nil
}

// variable checks that the last answer, a run's specification, carries
// the variable name with value want in clear, or, when want is empty,
// write-only with no value.
func (w *workerSteps) variable(name, want string) error {
	s, err := w.spec()
	if err != nil {
		return err
	}
	for _, v := range s.Environment {
		if v.Name != name {
			continue
		}
		switch {
		case want == "" && v.WriteOnly && v.Value == nil:
			return nil
		case want != "" && !v.WriteOnly && v.Value != nil && *v.Value == want:
			return nil
		}
		return fmt.Errorf("%w: the variable %s is %+v", harness.ErrStep, name, v)
	}
	return fmt.Errorf("%w: the specification has no variable %s", harness.ErrStep, name)
}

// source checks that the last answer, a run's specification, fetches the
// run's source by Git from url, its {name}s resolved, with a credential
// narrowed to the repository or not as narrowed says.
func (w *workerSteps) source(url, narrowed string) error {
	s, err := w.spec()
	if err != nil {
		return err
	}
	want := wire.RunSpecSource{Kind: wire.Git, Url: w.w.Resolve(url), Narrowed: narrowed == ""}
	if s.Source != want {
		return fmt.Errorf("%w: the source is %+v, want %+v", harness.ErrStep, s.Source, want)
	}
	return nil
}

// tool checks that the last answer, a run's specification, mounts the
// tool name at version, its {name}s resolved, downloaded unless
// notDownloaded is set, and masks well-known secrets as masking says.
func (w *workerSteps) tool(name, version, notDownloaded, masking string) error {
	s, err := w.spec()
	if err != nil {
		return err
	}
	want := wire.RunSpecTool{
		Name: wire.RunSpecToolName(name), Version: w.w.Resolve(version),
		Download: notDownloaded == "",
	}
	if s.Tool == nil || *s.Tool != want ||
		s.Stack.EnableWellKnownSecretMasking != (masking == "masks") {
		return fmt.Errorf("%w: the tool is %+v and masking %t, want %+v and %s", harness.ErrStep,
			s.Tool, s.Stack.EnableWellKnownSecretMasking, want, masking)
	}
	return nil
}

// terragrunt checks that the last answer, a run's specification, mounts
// Terragrunt at version driving the tool name at toolVersion, their
// {name}s resolved, both downloaded unless notDownloaded is set, and
// names a state backend unless without is set.
func (w *workerSteps) terragrunt(version, name, toolVersion, notDownloaded, without, mode string) error {
	s, err := w.spec()
	if err != nil {
		return err
	}
	tool := wire.RunSpecTool{
		Name: wire.RunSpecToolName(name), Version: w.w.Resolve(toolVersion),
		Download: notDownloaded == "",
	}
	tg := wire.RunSpecTerragrunt{
		Version: w.w.Resolve(version), Download: notDownloaded == "", RunAll: mode == "across every unit",
	}
	if s.Tool == nil || *s.Tool != tool || s.Terragrunt == nil || *s.Terragrunt != tg ||
		(s.StateBackend == nil) != (without != "") {
		return fmt.Errorf("%w: the tool is %+v, Terragrunt %+v and the state backend %+v; "+
			"want %+v, %+v and one unless without", harness.ErrStep, s.Tool, s.Terragrunt,
			s.StateBackend, tool, tg)
	}
	return nil
}

// noCredential checks that the sealed part, opened with the key of csr,
// holds no source credential.
func (w *workerSteps) noCredential(csr string) error {
	secrets, err := w.open(csr)
	if err != nil {
		return err
	}
	if c := secrets.SourceCredential; c != nil {
		return fmt.Errorf("%w: the secrets hold the source credential of %s", harness.ErrStep,
			c.Username)
	}
	return nil
}

// credential checks that the sealed part, opened with the key of csr,
// holds a source credential of username whose token neither the clear
// part nor any server's log names.
func (w *workerSteps) credential(csr, username string) error {
	secrets, err := w.open(csr)
	if err != nil {
		return err
	}
	c := secrets.SourceCredential
	if c == nil || c.Username != username || c.Token == "" {
		return fmt.Errorf("%w: the source credential is %v, want one of %s", harness.ErrStep,
			c != nil, username)
	}
	if bytes.Contains(w.w.Last().Body, []byte(c.Token)) {
		return fmt.Errorf("%w: the clear part names the source token", harness.ErrStep)
	}
	for i, srv := range w.w.Servers {
		if bytes.Contains(srv.Stdout(), []byte(c.Token)) {
			return fmt.Errorf("%w: server %d logged the source token", harness.ErrStep, i+1)
		}
	}
	return nil
}

// sealed opens the last answer's sealed part, a run's specification's,
// with the private key of the request kept as csr, and checks that it
// holds the secret name's value want, an in-run API token and a 256-bit
// artifact key.
func (w *workerSteps) sealed(csr, name, want string) error {
	secrets, err := w.open(csr)
	if err != nil {
		return err
	}
	if secrets.Environment[name] != want || secrets.ApiToken == "" ||
		len(secrets.ArtifactKey) != 32 {
		return fmt.Errorf("%w: %s is %q, with %d bytes of artifact key", harness.ErrStep, name,
			secrets.Environment[name], len(secrets.ArtifactKey))
	}
	return nil
}

// inRun keeps the in-run API token of the last answer's sealed part, a
// run's specification's opened with the private key of the request kept
// as csr, as the token name.
func (w *workerSteps) inRun(csr, name string) error {
	secrets, err := w.open(csr)
	if err != nil {
		return err
	}
	if secrets.ApiToken == "" {
		return fmt.Errorf("%w: the sealed part holds no in-run API token", harness.ErrStep)
	}
	w.w.Tokens[name] = secrets.ApiToken
	return nil
}

// artifactKey keeps, in hex, the run's artifact key from the last
// answer's sealed part, opened with the private key of the request kept
// as csr, as name, for a step that seals the run's artifacts to name.
func (w *workerSteps) artifactKey(csr, name string) error {
	secrets, err := w.open(csr)
	if err != nil {
		return err
	}
	if len(secrets.ArtifactKey) != 32 {
		return fmt.Errorf("%w: the sealed part's artifact key is %d bytes", harness.ErrStep,
			len(secrets.ArtifactKey))
	}
	w.w.IDs[name] = hex.EncodeToString(secrets.ArtifactKey)
	return nil
}

// open opens the last answer's sealed part, a run's specification's, with
// the private key of the request kept as csr, for the run and state
// version the specification names, refusing anything the API's schema
// does not name.
func (w *workerSteps) open(csr string) (wire.RunSpecSecrets, error) {
	var secrets wire.RunSpecSecrets
	s, err := w.spec()
	if err != nil {
		return secrets, err
	}
	key, ok := w.w.Keys[csr].(*ecdsa.PrivateKey)
	if !ok {
		return secrets, fmt.Errorf("%w: no P-256 key of %q", harness.ErrStep, csr)
	}
	priv, err := key.ECDH()
	if err != nil {
		return secrets, err
	}
	plain, err := seal.OpenEnvelope(priv, s.Run.Id, s.Run.StateVersion, s.Sealed)
	if err != nil {
		return secrets, fmt.Errorf("%w: the sealed part does not open: %w", harness.ErrStep, err)
	}
	dec := json.NewDecoder(bytes.NewReader(plain))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&secrets); err != nil {
		return secrets, fmt.Errorf("%w: the secrets: %w", harness.ErrStep, err)
	}
	return secrets, nil
}

// awsVariables are the names the run receives the credentials of an AWS
// role the server assumes in, none of which a worker's assumption sets.
var awsVariables = []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SECURITY_TOKEN", "AWS_SESSION_TOKEN"}

// assumes checks that the last answer, a run's specification, has its
// worker assume role alone, with its own AWS credentials, for the
// integration kept as integration and named name, with the external ID, session name, duration, region and
// session tags given, the tags as key=value, comma-separated and sorted by
// key; and that its clear part names no AWS credential variable.
func (w *workerSteps) assumes(role, integration, name, external, session string, seconds int, region, tags string) error {
	s, err := w.spec()
	if err != nil {
		return err
	}
	for _, v := range s.Environment {
		if slices.Contains(awsVariables, v.Name) {
			return fmt.Errorf("%w: the specification sets %s", harness.ErrStep, v.Name)
		}
	}
	if s.CloudAssumptions == nil || len(*s.CloudAssumptions) != 1 {
		return fmt.Errorf("%w: the specification assumes %+v", harness.ErrStep, s.CloudAssumptions)
	}
	a := (*s.CloudAssumptions)[0]
	keys := slices.Sorted(maps.Keys(a.Tags))
	got := make([]string, len(keys))
	for n, k := range keys {
		got[n] = k + "=" + a.Tags[k]
	}
	if a.RoleArn != role || a.IntegrationId != w.w.IDs[integration] || a.Integration != name ||
		a.ExternalId != w.w.Resolve(external) || a.SessionName != w.w.Resolve(session) ||
		int(a.DurationSeconds) != seconds || a.Region == nil || *a.Region != region ||
		strings.Join(got, ",") != w.w.Resolve(tags) || string(a.AssumeWith) != "WORKER_CREDENTIALS" {
		return fmt.Errorf("%w: the specification assumes %+v", harness.ErrStep, a)
	}
	return nil
}

// noAWS checks that the sealed part, opened with the key of csr, holds no
// AWS credential variable.
func (w *workerSteps) noAWS(csr string) error {
	secrets, err := w.open(csr)
	if err != nil {
		return err
	}
	for name := range secrets.Environment {
		if slices.Contains(awsVariables, name) {
			return fmt.Errorf("%w: the secrets hold %s", harness.ErrStep, name)
		}
	}
	return nil
}

// gcpVariables are the names a run receives a Google Cloud credential
// in, none of which the specification of a worker-generated
// integration's run sets.
var gcpVariables = []string{"GOOGLE_OAUTH_ACCESS_TOKEN", "GOOGLE_APPLICATION_CREDENTIALS"}

// gcpExchange checks that the last answer, a run's specification, has its
// worker exchange its pool's identity of provider, with an identity token
// for tokenAudience when given, at the workload identity provider wif for
// an access token of account with scopes, comma-separated, lasting
// seconds, for the integration named name of the run's stack; and that
// its clear part names no Google Cloud credential variable.
func (w *workerSteps) gcpExchange(provider, tokenAudience, wif, account, scopes string, seconds int, name string) error {
	s, err := w.spec()
	if err != nil {
		return err
	}
	for _, v := range s.Environment {
		if slices.Contains(gcpVariables, v.Name) {
			return fmt.Errorf("%w: the specification sets %s", harness.ErrStep, v.Name)
		}
	}
	x := s.GcpExchange
	if x == nil {
		return fmt.Errorf("%w: the specification has its worker exchange nothing for Google Cloud", harness.ErrStep)
	}
	gotAudience := ""
	if x.TokenAudience != nil {
		gotAudience = *x.TokenAudience
	}
	if string(x.IdentityProvider) != provider || gotAudience != tokenAudience || x.Audience != "//iam.googleapis.com/"+wif ||
		x.ServiceAccount != account || !slices.Equal(x.Scopes, strings.Split(scopes, ", ")) ||
		int(x.LifetimeSeconds) != seconds || x.Integration != name || len(x.IntegrationId) != 26 {
		return fmt.Errorf("%w: the specification exchanges %+v", harness.ErrStep, *x)
	}
	return nil
}

// noGCP checks that the sealed part, opened with the key of csr, holds no
// Google Cloud credential variable.
func (w *workerSteps) noGCP(csr string) error {
	secrets, err := w.open(csr)
	if err != nil {
		return err
	}
	for name := range secrets.Environment {
		if slices.Contains(gcpVariables, name) {
			return fmt.Errorf("%w: the secrets hold %s", harness.ErrStep, name)
		}
	}
	return nil
}

package workers

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/go-jose/go-jose/v4"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// workerSteps make a pool key's certificate signing request, check the
// pool token a pool answers against the pool CA and the pool's row,
// register and poll launchers through the worker API's generated client,
// and check a run's specification, opening its sealed part with the
// pool's key.
//
// ref: decision 0008 § "The worker API", § "The run specification and its
// secrets"
type workerSteps struct {
	legacy   bool
	public   bool
	expired  bool
	liveness map[string]workerLiveness
	// owner and slot, when set, are the hosting owner and slot the next
	// registration names.
	owner *kernel.WorkerOwner
	slot  *int32
	w     *harness.World
	// certs are the pool certificates by the name their serial is kept
	// as, each with its pool's ID.
	certs map[string]poolCert
	// registrations are each launcher's last signed registration.
	registrations map[string]string
	// versions are the versions each replica reports, by replica.
	versions map[string]string
	// held are each launcher's poll in flight.
	held map[string]chan harness.Response
}

type poolCert struct {
	cert *x509.Certificate
	pool string
}

func (w *workerSteps) register(sc *godog.ScenarioContext) {
	w.certs = map[string]poolCert{}
	w.liveness = map[string]workerLiveness{}
	w.registrations, w.held = map[string]string{}, map[string]chan harness.Response{}
	sc.Step(`^a certificate signing request for an? (P-256|P-384|RSA) key is kept as "(\w+)"$`,
		w.request)
	harness.ProcessOnly(sc,
		`^the answer's pool token names the pool "(\w+)" and chains to the pool CA, its serial kept as "(\w+)"$`,
		w.token,
	)
	sc.Step(`^the answer's pool token names the pool "(\w+)" and certifies the key of "(\w+)"$`, w.certifies)
	sc.Step(`^the answer's pool token names the pool "(\w+)" and certifies the key of "(\w+)", kept as "(\w+)"$`, w.certifiesKept)
	harness.ProcessOnly(sc, `^worker "(\w+)" liveness is kept as "(\w+)"$`, w.keepLiveness)
	harness.ProcessOnly(sc, `^worker "(\w+)" liveness matches "(\w+)"$`, w.sameLiveness)
	sc.Step(`^worker token "(\w+)" carries certificate generation "(\w+)"$`, w.tokenGeneration)
	sc.Step(`^the renewed worker session is kept as "(\w+)" for worker "(\w+)"$`, w.keepRenewed)
	harness.ProcessOnly(sc, `^the pool "(\w+)" no longer has the serial kept as "(\w+)"$`, w.replaced)
	sc.Step(
		`^the launcher "(\w+)" registers with the key of "(\w+)" and the certificate "(\w+)"(?: as the worker "(\w+)")? through ([AB])$`,
		w.registerLauncher,
	)
	sc.Step(`^the public launcher "(\w+)" registers with the key of "(\w+)" and the certificate "(\w+)"(?: as the worker "(\w+)")? through ([AB])$`,
		func(ctx context.Context, launcher, key, cert, named, replica string) error {
			w.public = true
			defer func() { w.public = false }()
			return w.registerLauncher(ctx, launcher, key, cert, named, replica)
		})
	sc.Step(`^the public launcher "(\w+)" registers an expired proof with the key of "(\w+)" and the certificate "(\w+)" through ([AB])$`,
		func(ctx context.Context, launcher, key, cert, replica string) error {
			w.public, w.expired = true, true
			defer func() { w.public, w.expired = false, false }()
			return w.registerLauncher(ctx, launcher, key, cert, "", replica)
		})
	sc.Step(
		`^the legacy launcher "(\w+)" registers without plan sanitization with the key of "(\w+)" and the certificate "(\w+)" through ([AB])$`,
		func(ctx context.Context, launcher, key, cert, replica string) error {
			w.legacy = true
			defer func() { w.legacy = false }()
			return w.registerLauncher(ctx, launcher, key, cert, "", replica)
		},
	)
	sc.Step(`^the launcher "(\w+)" sends its registration again through ([AB])$`, w.replay)
	w.hosting(sc)
	harness.ProcessOnly(sc, `^the launcher "(\w+)" holds a poll with '([^']*)' through ([AB])$`, w.hold)
	harness.ProcessOnly(sc, `^the launcher "(\w+)" polls with '([^']*)' through ([AB])$`, w.pollAsync)
	sc.Step(`^the (?:held )?poll of "(\w+)" answers within (\d+) seconds$`, w.answered)
	harness.ProcessOnly(sc, `^public pool credential persistence is refused$`, func(ctx context.Context) error {
		_, err := w.w.Query(ctx, `ALTER TABLE worker_public_pool ADD CONSTRAINT refuse_credential_rotation CHECK(version=1)`)
		return err
	})
	harness.ProcessOnly(sc, `^public pool credential persistence is restored$`, func(ctx context.Context) error {
		_, err := w.w.Query(ctx, `ALTER TABLE worker_public_pool DROP CONSTRAINT refuse_credential_rotation`)
		return err
	})
	harness.ProcessOnly(sc, `^the answer has no worker assignment$`, func() error {
		var out wire.PollResult
		if err := json.Unmarshal(w.w.Last().Body, &out); err != nil {
			return fmt.Errorf("poll response: %w", err)
		}
		if out.Assignment != nil {
			return fmt.Errorf("%w: poll unexpectedly assigned work", harness.ErrStep)
		}
		return nil
	})
	sc.Step(`^the answer lists the workers "([^"]*)"$`, w.lists)
	sc.Step(`^the answer assigns the run "(\w+)", its run token kept as "(\w+)"$`, w.assigned)
	sc.Step(`^the specification names the run "(\w+)" of the accountAdmin account, kept as "(\w+)"$`,
		w.account)
	sc.Step(`^the specification's variable "(\w+)" is "([^"]+)"$`, w.variable)
	sc.Step(`^the specification's variable "(\w+)" is write-only$`,
		func(name string) error { return w.variable(name, "") })
	sc.Step(
		`^the specification's sealed part opens with the key of "(\w+)" to the secret "(\w+)" as "([^"]*)"$`,
		w.sealed,
	)
	sc.Step(
		`^the specification fetches its source by Git from "([^"]+)", (not )?narrowed$`,
		w.source,
	)
	sc.Step(
		`^the specification mounts (terraform|tofu) "([^"]+)", (not )?downloaded, and (masks|does not mask) well-known secrets$`,
		w.tool,
	)
	sc.Step(
		`^the specification mounts terragrunt "([^"]+)" driving (terraform|tofu) "([^"]+)", (not )?downloaded, with(out)? a state backend, (across every unit|in the project root's unit alone)$`,
		w.terragrunt,
	)
	sc.Step(
		`^the specification has its worker assume the AWS role "([^"]+)" of the integration "(\w+)" named "([^"]+)" `+
			`with the external ID "([^"]+)", the session name "([^"]+)", (\d+) seconds, the region "([^"]+)" `+
			`and the session tags "([^"]*)", and sets no AWS variable$`,
		w.assumes,
	)
	sc.Step(
		`^the specification's sealed part opens with the key of "(\w+)" to no AWS credential$`,
		w.noAWS,
	)
	sc.Step(
		`^the specification has its worker exchange its pool's (AWS_IAM_ROLE|AZURE_MANAGED_IDENTITY|GCP_SERVICE_ACCOUNT) identity`+
			`(?: for the audience "([^"]+)")? at the provider "([^"]+)" for a token of "([^"]+)" with the scopes "([^"]+)" `+
			`for (\d+) seconds, for the integration named "([^"]+)", and sets no Google Cloud variable$`,
		w.gcpExchange,
	)
	sc.Step(
		`^the specification's sealed part opens with the key of "(\w+)" to no Google Cloud credential$`,
		w.noGCP,
	)
	sc.Step(
		`^the specification's sealed part opens with the key of "(\w+)" to no source credential$`,
		w.noCredential,
	)
	sc.Step(
		`^the specification's sealed part opens with the key of "(\w+)" to the source credential of "([^"]+)", whose token neither the answer nor a server's log names$`,
		w.credential,
	)
	sc.Step(
		`^the specification's sealed part opens with the key of "(\w+)" to an in-run API token, kept as "(\w+)"$`,
		w.inRun,
	)
	sc.Step(
		`^the specification's sealed part opens with the key of "(\w+)" to the run's artifact key, kept as "(\w+)"$`,
		w.artifactKey,
	)
}

// request keeps base64 of the PEM of a certificate signing request for a
// new key of kind as name, for a request body to name as {name}.
func (w *workerSteps) request(kind, name string) error {
	var key crypto.Signer
	var err error
	switch kind {
	case "P-256":
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case "P-384":
		key, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	default:
		key, err = rsa.GenerateKey(rand.Reader, 2048)
	}
	if err != nil {
		return fmt.Errorf("a %s key: %w", kind, err)
	}
	w.w.Keys[name] = key
	der, err := x509.CreateCertificateRequest(rand.Reader,
		&x509.CertificateRequest{Subject: pkix.Name{CommonName: "acceptance"}}, key)
	if err != nil {
		return fmt.Errorf("a %s key's request: %w", kind, err)
	}
	w.w.IDs[name] = base64.StdEncoding.EncodeToString(
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
	return nil
}

// poolToken decodes the last answer's config, a pool token, checks that
// it names the pool kept as pool, and returns the pool's ID and the
// certificate it carries.
func (w *workerSteps) poolToken(pool string) (string, *x509.Certificate, error) {
	r := w.w.Last()
	var v struct {
		Config string `json:"config"`
	}
	if json.Unmarshal(r.Body, &v) != nil || v.Config == "" {
		return "", nil, fmt.Errorf("%w: no pool token in %d %s", harness.ErrStep, r.Status, r.Body)
	}
	raw, err := base64.StdEncoding.DecodeString(v.Config)
	if err != nil {
		return "", nil, fmt.Errorf("%w: the pool token is not base64: %w", harness.ErrStep, err)
	}
	var t struct {
		Version     int    `json:"version"`
		Endpoint    string `json:"endpoint"`
		Pool        string `json:"pool"`
		Certificate string `json:"certificate"`
	}
	if err := json.Unmarshal(raw, &t); err != nil {
		return "", nil, fmt.Errorf("%w: the pool token is not JSON: %w", harness.ErrStep, err)
	}
	if t.Version != 1 || t.Endpoint == "" || t.Pool != w.w.IDs[pool] {
		return "", nil, fmt.Errorf("%w: the pool token is %s", harness.ErrStep, raw)
	}
	block, _ := pem.Decode([]byte(t.Certificate))
	if block == nil {
		return "", nil, fmt.Errorf("%w: the pool token carries no certificate", harness.ErrStep)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", nil, fmt.Errorf("%w: the pool certificate: %w", harness.ErrStep, err)
	}
	return t.Pool, cert, nil
}

// certifies checks that the last answer's pool token names the pool kept
// as pool and certifies the public half of the key of the request kept as
// csr.
func (w *workerSteps) certifies(pool, csr string) error {
	_, cert, err := w.poolToken(pool)
	if err != nil {
		return err
	}
	key, ok := w.w.Keys[csr]
	if !ok {
		return fmt.Errorf("%w: no key of the request %q", harness.ErrStep, csr)
	}
	public, ok := key.Public().(interface{ Equal(crypto.PublicKey) bool })
	if !ok || !public.Equal(cert.PublicKey) {
		return fmt.Errorf("%w: the pool certificate certifies another key than %q's", harness.ErrStep, csr)
	}
	return nil
}

// certifiesKept checks what certifies checks and keeps the pool's
// certificate as name, for the steps that bind its pool and register its
// workers. It reads no database, so it runs on either target; the chain to
// the pool CA is the process-only token step's proof.
func (w *workerSteps) certifiesKept(pool, csr, name string) error {
	if err := w.certifies(pool, csr); err != nil {
		return err
	}
	id, cert, err := w.poolToken(pool)
	if err != nil {
		return err
	}
	w.certs[name] = poolCert{cert: cert, pool: id}
	return nil
}

// token checks that the last answer's pool token names the pool kept as
// pool, that its certificate chains to the pool CA the database keeps and
// carries the pool's serial, and keeps the serial as name.
func (w *workerSteps) token(ctx context.Context, pool, name string) error {
	id, cert, err := w.poolToken(pool)
	if err != nil {
		return err
	}
	var ca []byte
	var serial int64
	if err := w.row(ctx, `SELECT c.certificate, p.serial FROM worker_pool_ca c,
		(SELECT id,serial FROM worker_pools UNION ALL SELECT id,serial FROM worker_public_pool) p
		WHERE p.id = $1`, []any{harness.UUIDOf(id)}, &ca, &serial); err != nil {
		return err
	}
	root, err := x509.ParseCertificate(ca)
	if err != nil {
		return fmt.Errorf("%w: the pool CA: %w", harness.ErrStep, err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(root)
	if _, err := cert.Verify(x509.VerifyOptions{
		Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}); err != nil {
		return fmt.Errorf(
			"%w: the pool certificate does not chain to the pool CA: %w",
			harness.ErrStep,
			err,
		)
	}
	if !cert.SerialNumber.IsInt64() || cert.SerialNumber.Int64() != serial {
		return fmt.Errorf("%w: the certificate's serial is %s, the pool's %d", harness.ErrStep,
			cert.SerialNumber, serial)
	}
	w.w.IDs[name] = strconv.FormatInt(serial, 10)
	w.certs[name] = poolCert{cert: cert, pool: id}
	return nil
}

// replaced checks that the pool kept as pool has a serial other than the
// one kept as name, so a registration under the old certificate is
// refused.
func (w *workerSteps) replaced(ctx context.Context, pool, name string) error {
	var serial int64
	if err := w.row(ctx, `SELECT serial FROM worker_pools WHERE id = $1`,
		[]any{harness.UUIDOf(w.w.IDs[pool])}, &serial); err != nil {
		return err
	}
	if strconv.FormatInt(serial, 10) == w.w.IDs[name] {
		return fmt.Errorf("%w: the pool still has the serial %d", harness.ErrStep, serial)
	}
	return nil
}

// row scans the one row query answers into dest.
func (w *workerSteps) row(ctx context.Context, query string, args []any, dest ...any) error {
	return w.w.Row(ctx, query, args, dest...)
}

// wire is a client of the worker API through replica.
func (w *workerSteps) wire(replica string) (*wire.ClientWithResponses, error) {
	i := 0
	if replica == "B" {
		i = 1
	}
	c, err := wire.NewClientWithResponses("http://" + w.w.Servers[i].API + "/worker/v1")
	if err != nil {
		return nil, fmt.Errorf("worker client: %w", err)
	}
	return c, nil
}

// registerLauncher signs a registration with the key of key under the
// certificate kept as cert, naming the worker kept as named when set, and
// sends it through replica. A registration answered 200 keeps its worker
// as launcher and its session token as the token launcher.
func (w *workerSteps) registerLauncher(ctx context.Context, launcher, key, cert, named, replica string) error {
	pc, ok := w.certs[cert]
	if !ok || w.w.Keys[key] == nil {
		return fmt.Errorf("%w: no certificate %q or key %q", harness.ErrStep, cert, key)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: w.w.Keys[key]},
		(&jose.SignerOptions{}).WithHeader("x5c",
			[]string{base64.StdEncoding.EncodeToString(pc.cert.Raw)}))
	if err != nil {
		return fmt.Errorf("signer: %w", err)
	}
	version, err := w.serverVersion(ctx, replica)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"pool": pc.pool, "iat": time.Now().Unix(), "jti": kernel.NewULID().String(),
		"capabilities": []string{"plan-sanitization-v1"}, "version": version, "os": "linux", "arch": "amd64",
		"metadata": map[string]string{"host": launcher},
	}
	if w.expired {
		payload["iat"] = time.Now().Add(-time.Hour).Unix()
	}
	if w.public {
		payload["capabilities"] = []string{"plan-sanitization-v1", "public-pool-v1"}
	}
	if w.legacy {
		delete(payload, "capabilities")
	}
	if named != "" {
		payload["worker"] = w.w.IDs[named]
	}
	if w.owner != nil {
		payload["owner"] = *w.owner
	}
	if w.slot != nil {
		payload["slot"] = *w.slot
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("registration: %w", err)
	}
	obj, err := signer.Sign(b)
	if err != nil {
		return fmt.Errorf("sign: %w", err)
	}
	raw, err := obj.CompactSerialize()
	if err != nil {
		return fmt.Errorf("sign: %w", err)
	}
	w.registrations[launcher] = raw
	return w.replay(ctx, launcher, replica)
}

// serverVersion is the version replica reports at GET /api/v1/version,
// read once per scenario. A launcher registers with it because a server
// stamped with a release accepts only launchers of its own minor version
// and the one before, and a devel server, which reports devel, accepts
// every launcher. The read goes through the replica's client, which holds
// the accountAdmin tenant's token, and stays out of the scenario's
// answers, so a step reading the last answer reads the registration's.
func (w *workerSteps) serverVersion(ctx context.Context, replica string) (string, error) {
	if v, ok := w.versions[replica]; ok {
		return v, nil
	}
	i := 0
	if replica == "B" {
		i = 1
	}
	if i >= len(w.w.APIs) {
		return "", fmt.Errorf("%w: no API client of replica %s", harness.ErrStep, replica)
	}
	r, err := w.w.APIs[i].Do(ctx, http.MethodGet, "/api/v1/version", nil)
	if r == nil {
		return "", fmt.Errorf("server version: %w", err)
	}
	var build struct {
		Version string `json:"version"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &build) != nil || build.Version == "" {
		return "", fmt.Errorf("%w: the server's version answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	if w.versions == nil {
		w.versions = map[string]string{}
	}
	w.versions[replica] = build.Version
	return build.Version, nil
}

// replay sends launcher's last registration through replica, with no
// token.
func (w *workerSteps) replay(ctx context.Context, launcher, replica string) error {
	r, err := w.w.Do(ctx, replica, "", http.MethodPost, "/worker/v1/register",
		wire.WorkerRegisterJSONRequestBody{Registration: w.registrations[launcher]})
	if err != nil && r.Status == 0 {
		return err
	}
	var reg wire.Registration
	if r.Status == http.StatusOK {
		if err := json.Unmarshal(r.Body, &reg); err != nil {
			return fmt.Errorf("%w: the registration answered %s", harness.ErrStep, r.Body)
		}
		w.w.IDs[launcher] = reg.Worker
		w.w.Tokens[launcher] = reg.SessionToken
	}
	return nil
}

// hold sends a poll of raw for launcher through replica, which the
// server may hold, and returns once the server has marked the worker seen
// by it, which a poll reporting busy shows.
func (w *workerSteps) hold(ctx context.Context, launcher, raw, replica string) error {
	var in wire.WorkerPollJSONRequestBody
	if err := json.Unmarshal([]byte(raw), &in); err != nil || !in.Busy {
		return fmt.Errorf("%w: a held poll reports busy: %s", harness.ErrStep, raw)
	}
	if err := w.pollAsync(ctx, launcher, raw, replica); err != nil {
		return err
	}
	return deps.Eventually(
		ctx,
		"the held poll's worker busy",
		func(ctx context.Context) (bool, error) {
			var busy bool
			err := w.row(ctx, `SELECT busy FROM workers WHERE id = $1`,
				[]any{harness.UUIDOf(w.w.IDs[launcher])}, &busy)
			return busy, err
		},
	)
}

// pollAsync sends launcher's poll of raw, its placeholders resolved,
// without waiting for its answer, which answered then waits for.
func (w *workerSteps) pollAsync(ctx context.Context, launcher, raw, replica string) error {
	c, err := w.wire(replica)
	if err != nil {
		return err
	}
	var in wire.WorkerPollJSONRequestBody
	if err := json.Unmarshal([]byte(w.w.Resolve(raw)), &in); err != nil {
		return fmt.Errorf("%w: a poll's body: %s: %w", harness.ErrStep, raw, err)
	}
	token := w.w.Tokens[launcher]
	done := make(chan harness.Response, 1)
	w.held[launcher] = done
	go func() {
		resp, err := c.WorkerPollWithResponse(context.WithoutCancel(ctx), in,
			func(_ context.Context, r *http.Request) error {
				r.Header.Set("Authorization", "Bearer "+token)
				return nil
			})
		if err != nil {
			done <- harness.Response{Err: err}
			return
		}
		done <- harness.Response{Status: resp.StatusCode(), Header: resp.HTTPResponse.Header, Body: resp.Body}
	}()
	return nil
}

// answered waits up to secs for launcher's poll to answer, and makes its
// answer the last.
func (w *workerSteps) answered(launcher string, secs int) error {
	select {
	case r := <-w.held[launcher]:
		if r.Status == 0 {
			return fmt.Errorf("%w: the held poll failed: %w", harness.ErrStep, r.Err)
		}
		w.w.Sent = append(w.w.Sent, r)
		return nil
	case <-time.After(time.Duration(secs) * time.Second):
		return fmt.Errorf(
			"%w: the poll of %q did not answer within %ds",
			harness.ErrStep,
			launcher,
			secs,
		)
	}
}

// lists checks the last answer, a page of workers, against the workers
// kept as want, comma-separated, in the page's order.
func (w *workerSteps) lists(want string) error {
	var page struct {
		Edges []struct {
			Node struct {
				ID string `json:"id"`
			} `json:"node"`
		} `json:"edges"`
	}
	r := w.w.Last()
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &page) != nil {
		return fmt.Errorf("%w: answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	var got, wanted []string
	for _, e := range page.Edges {
		got = append(got, e.Node.ID)
	}
	for name := range strings.SplitSeq(want, ",") {
		if name = strings.TrimSpace(name); name != "" {
			wanted = append(wanted, w.w.IDs[name])
		}
	}
	if !slices.Equal(got, wanted) {
		return fmt.Errorf("%w: the workers are %v, want %v", harness.ErrStep, got, wanted)
	}
	return nil
}

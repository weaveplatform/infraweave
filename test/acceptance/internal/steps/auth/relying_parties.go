package auth

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	rbacv1client "k8s.io/client-go/kubernetes/typed/rbac/v1"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// relyingPartySteps stand up the generic relying parties a run's OIDC
// federation token reaches with no integration in infraweave: Vault's jwt
// auth method and a Kubernetes API server's JWT authenticator, each of
// which discovers the scenario's issuer through an HTTPS front its
// container dials, and trusts the front's certificate authority. The
// scenario's servers name the front as auth.federation.issuer, so the
// tokens' iss is the URL the relying parties discover, and their aud the
// front's host followed by the account's slug. A run reaches each relying
// party on the host's loopback, through the ports the scenario adds to
// harness.World.HostPorts.
//
// ref: decision 0006 § "OIDC federation token"
// ref: report 12 section 6.6
type relyingPartySteps struct {
	w     *harness.World
	front *harness.IssuerFront
	// vault is the shared Vault, and mount the path of the scenario's own
	// jwt auth method, which also names its policy and secret.
	vault *deps.Vault
	mount string
	// cluster is the scenario's own Kubernetes control plane, kubeCA its
	// certificate authority, and core and rbac its administrator's clients.
	cluster *deps.KubernetesAPI
	kubeCA  []byte
	core    corev1client.CoreV1Interface
	rbac    rbacv1client.RbacV1Interface
	// tokens are the tokens the scenario signed itself, by name.
	tokens map[string]string
}

// vaultSecret is what the scenario's Vault secret holds, which a run
// prints once it has read it.
const vaultSecret = "opened through federation"

// fixtures is where the relying parties' configuration is committed.
const fixtures = "test/fixtures/federation"

func (r *relyingPartySteps) register(sc *godog.ScenarioContext) {
	sc.After(func(ctx context.Context, _ *godog.Scenario, failed error) (context.Context, error) {
		ctx = context.WithoutCancel(ctx)
		var err error
		if r.front != nil {
			err = r.front.Close(ctx)
		}
		if failed != nil && r.cluster != nil {
			err = errors.Join(err, r.evidence(ctx))
		}
		return ctx, errors.Join(err, r.cluster.Terminate(ctx))
	})
	harness.ProcessOnly(sc, `^two infraweave servers, A and B, on one database, with an operator key and the federation issuer `+
		`at an HTTPS front relying parties reach$`, r.servers)
	harness.ProcessOnly(sc, `^Vault's jwt auth method trusts the issuer$`, r.vaultTrusts)
	sc.Step(`^Vault's jwt auth method holds the role "([\w-]+)" of the fixture "([^"]+)"$`, r.vaultRole)
	harness.ProcessOnly(sc, `^a token of a proposed run of the stack "(\w+)" in the space "(\w+)", signed by the active `+
		`(federation|api-token) key(, expired an hour ago)?, is kept as "(\w+)"$`, r.sign)
	sc.Step(`^Vault's role "([\w-]+)" (admits|refuses) the token "(\w+)"(?:, answering "([^"]+)")?$`, r.vaultLogin)
	harness.ProcessOnly(sc, `^a Kubernetes API server authenticates the issuer's tokens for the audience "([^"]+)" as their sub$`,
		r.kubernetes)
	sc.Step(`^the Kubernetes ConfigMap "([\w-]+)" holds "([^"]+)"$`, r.configMap)
	sc.Step(`^a Kubernetes RoleBinding lets the user "([^"]+)" get the ConfigMap "([\w-]+)"$`, r.roleBinding)
	sc.Step(`^the Kubernetes API server eventually admits the token "(\w+)" as the user "([^"]+)"$`, r.admitted)
}

// evidence writes the Kubernetes control plane's log, which says why its
// JWT authenticator refused a token, beside the failed scenario's other
// evidence.
func (r *relyingPartySteps) evidence(ctx context.Context) error {
	return r.writeEvidence(ctx, r.cluster.Logs)
}

// writeEvidence writes what logs returns to kubernetes-api.log in the
// scenario's evidence directory. A failed read leaves the directory in place
// with kubernetes-api.log.error naming the failure, and returns it, so the
// hook's caller joins it to the scenario's own error instead of losing either.
func (r *relyingPartySteps) writeEvidence(ctx context.Context, logs func(context.Context) ([]byte, error)) error {
	dir := filepath.Join(r.w.Suite.Out, harness.Slug(r.w.Name))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("evidence: %w", err)
	}
	b, readErr := logs(ctx)
	if readErr != nil {
		note := []byte(readErr.Error() + "\n")
		return errors.Join(readErr, os.WriteFile(filepath.Join(dir, "kubernetes-api.log.error"), note, 0o600)) //nolint:wrapcheck // names the container
	}
	if err := os.WriteFile(filepath.Join(dir, "kubernetes-api.log"), b, 0o600); err != nil {
		return fmt.Errorf("evidence: %w", err)
	}
	return nil
}

// servers binds the HTTPS front, starts the scenario's two servers with
// the operator key and the front as their federation issuer, and serves
// the front to both. It keeps the issuer as issuer, its host as
// issuer.host, and the audiences of the accountAdmin and otherAccount accounts'
// tokens as audience and audience.other.
func (r *relyingPartySteps) servers(ctx context.Context) error {
	listen, err := harness.ContainerListenHost(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names the Docker call
	}
	if r.front, err = harness.ReserveIssuerFront(ctx, listen); err != nil {
		return err //nolint:wrapcheck // names the listener
	}
	auth := harness.OperatorAuth()
	auth["federation"] = map[string]any{"issuer": r.front.URL}
	r.w.Settings["auth"] = auth
	if err := r.w.TwoReplicas(ctx); err != nil {
		return err //nolint:wrapcheck // names the server
	}
	apis := make([]string, 0, len(r.w.Servers))
	for _, s := range r.w.Servers {
		apis = append(apis, s.API)
	}
	if err := r.front.Serve(apis); err != nil {
		return err //nolint:wrapcheck // names the fault
	}
	host := r.front.Host()
	r.w.IDs["issuer"], r.w.IDs["issuer.host"] = r.front.URL, host
	r.w.IDs["audience"] = host + "/" + harness.AccountAdmin.Slug
	r.w.IDs["audience.other"] = host + "/" + harness.OtherAccount.Slug
	return nil
}

func (r *relyingPartySteps) issuer() (*harness.IssuerFront, error) {
	if r.front == nil {
		return nil, fmt.Errorf("%w: the scenario's servers have no HTTPS front as their issuer", harness.ErrStep)
	}
	return r.front, nil
}

// vaultConfig is the jwt auth method's configuration: it discovers issuer
// through its discovery document, trusting ca, accepts only tokens whose
// iss is issuer, and every algorithm a federation key may sign, so a
// token of another key fails on its key, not its algorithm.
func vaultConfig(issuer string, ca []byte) ([]byte, error) {
	b, err := json.Marshal(map[string]any{
		"oidc_discovery_url": issuer, "oidc_discovery_ca_pem": string(ca), "bound_issuer": issuer,
		"jwt_supported_algs": []string{"RS256", "PS256", "ES256"},
	})
	if err != nil {
		return nil, fmt.Errorf("the jwt auth method's configuration: %w", err)
	}
	return b, nil
}

// vaultPolicy is the policy a role of mount grants: reading the secrets
// under secret/mount alone.
func vaultPolicy(mount string) ([]byte, error) {
	b, err := json.Marshal(map[string]string{
		"policy": fmt.Sprintf("path %q {\n  capabilities = [\"read\"]\n}\n", "secret/data/"+mount+"/*"),
	})
	if err != nil {
		return nil, fmt.Errorf("the policy: %w", err)
	}
	return b, nil
}

// vaultTrusts mounts a jwt auth method of the scenario's own on the
// shared Vault, configured to discover the issuer, with a policy of the
// same name that reads its secret, which it writes. It keeps the Vault
// address a run dials as vault.addr, the method's path as vault.auth,
// the policy as vault.policy and the secret's API path as vault.secret.
func (r *relyingPartySteps) vaultTrusts(ctx context.Context) error {
	front, err := r.issuer()
	if err != nil {
		return err
	}
	if r.vault, err = r.w.Suite.Deps.Vault(ctx); err != nil {
		return err //nolint:wrapcheck // names @vault
	}
	r.mount = fmt.Sprintf("jwt-%d", r.w.Suite.Deps.Serial())
	config, err := vaultConfig(front.URL, front.CA)
	if err != nil {
		return err
	}
	policy, err := vaultPolicy(r.mount)
	if err != nil {
		return err
	}
	secret := "secret/data/" + r.mount + "/database"
	for _, call := range []struct{ path, body string }{
		{"sys/auth/" + r.mount, `{"type":"jwt"}`},
		{"auth/" + r.mount + "/config", string(config)},
		{"sys/policies/acl/" + r.mount, string(policy)},
		{secret, `{"data":{"value":"` + vaultSecret + `"}}`},
	} {
		if err := r.vault.Post(ctx, call.path, call.body); err != nil {
			return fmt.Errorf("%w: %w", harness.ErrStep, err)
		}
	}
	r.w.IDs["vault.addr"] = "http://127.0.0.1:" + r.vault.Port
	r.w.IDs["vault.auth"], r.w.IDs["vault.policy"], r.w.IDs["vault.secret"] = r.mount, r.mount, secret
	r.w.HostPorts = append(r.w.HostPorts, r.vault.Port)
	return nil
}

// vaultRole writes the role name of the scenario's jwt auth method from
// the fixture at path below test/fixtures/federation, with the scenario's
// names resolved.
func (r *relyingPartySteps) vaultRole(ctx context.Context, name, path string) error {
	if r.mount == "" {
		return fmt.Errorf("%w: Vault does not trust the issuer yet", harness.ErrStep)
	}
	b, err := repofiles.Read(r.w.Suite.T, fixtures+"/"+path)
	if err != nil {
		return fmt.Errorf("%w: the fixture %s: %w", harness.ErrStep, path, err)
	}
	if err := r.vault.Post(ctx, "auth/"+r.mount+"/role/"+name, r.w.Resolve(string(b))); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	return nil
}

// proposedRun is the claims of a token of a proposed run of the stack in
// space, a space directly below the accountAdmin account's top one, under the
// default subject template, issued at iat for an hour.
func proposedRun(issuer, audience, stack, space string, iat time.Time) map[string]any {
	return map[string]any{
		"iss": issuer, "aud": audience, "sub": "space:" + space + ":stack:" + stack + ":run_type:PROPOSED:scope:read",
		"exp": iat.Add(time.Hour).Unix(), "iat": iat.Unix(), "nbf": iat.Unix(), "jti": kernel.NewULID().String(),
		"spaceId": space, "spacePath": "/" + harness.AccountAdmin.Slug + "/" + space,
		"callerType": "stack", "callerId": stack, "runType": "PROPOSED", "runId": kernel.NewULID().String(),
		"scope": "read",
	}
}

// sign signs a token of a proposed run's claims, for the issuer and the
// accountAdmin account's audience, with the active key of purpose, issued now or,
// when expired, two hours ago, and keeps it as name.
func (r *relyingPartySteps) sign(ctx context.Context, stack, space, purpose, expired, name string) error {
	front, err := r.issuer()
	if err != nil {
		return err
	}
	iat := time.Now()
	if expired != "" {
		iat = iat.Add(-2 * time.Hour)
	}
	raw, err := signWithActive(ctx, r.w, purpose, proposedRun(front.URL, r.w.IDs["audience"], stack, space, iat))
	if err != nil {
		return err
	}
	if r.tokens == nil {
		r.tokens = map[string]string{}
	}
	r.tokens[name] = raw
	return nil
}

func (r *relyingPartySteps) token(name string) (string, error) {
	raw, ok := r.tokens[name]
	if !ok {
		return "", fmt.Errorf("%w: no token kept as %q", harness.ErrStep, name)
	}
	return raw, nil
}

// vaultLogin presents the kept token to the role of the scenario's jwt
// auth method. An admitted token's Vault token must read the scenario's
// secret; a refused one's answer must hold want.
func (r *relyingPartySteps) vaultLogin(ctx context.Context, role, outcome, name, want string) error {
	raw, err := r.token(name)
	if err != nil {
		return err
	}
	if r.mount == "" {
		return fmt.Errorf("%w: Vault does not trust the issuer yet", harness.ErrStep)
	}
	body, err := json.Marshal(map[string]string{"role": role, "jwt": raw})
	if err != nil {
		return fmt.Errorf("the login: %w", err)
	}
	status, answer, err := r.vault.Send(ctx, "auth/"+r.mount+"/login", string(body), "")
	if err != nil {
		return err //nolint:wrapcheck // names the call
	}
	if outcome == "refuses" {
		if status < http.StatusBadRequest || !strings.Contains(string(answer), want) {
			return fmt.Errorf("%w: Vault's role %s answered the token %s %d %s, want a refusal holding %q",
				harness.ErrStep, role, name, status, answer, want)
		}
		return nil
	}
	var login struct {
		Auth struct {
			ClientToken string `json:"client_token"` //nolint:tagliatelle // Vault's name
		} `json:"auth"`
	}
	if status != http.StatusOK || json.Unmarshal(answer, &login) != nil || login.Auth.ClientToken == "" {
		return fmt.Errorf("%w: Vault's role %s answered the token %s %d %s", harness.ErrStep, role, name, status, answer)
	}
	return r.readSecret(ctx, login.Auth.ClientToken)
}

// readSecret reads the scenario's secret with a Vault token.
func (r *relyingPartySteps) readSecret(ctx context.Context, token string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.vault.Addr+"/v1/"+r.w.IDs["vault.secret"], nil)
	if err != nil {
		return fmt.Errorf("read the secret: %w", err)
	}
	req.Header.Set("X-Vault-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("read the secret: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !bytes.Contains(b, []byte(vaultSecret)) {
		return fmt.Errorf("%w: the role's Vault token read the secret as %d %s", harness.ErrStep, resp.StatusCode, b)
	}
	return nil
}

// authenticationConfiguration is the API server's structured
// authentication configuration: one JWT authenticator for issuer, which
// it discovers trusting ca, accepting tokens whose aud is audience, whose
// user is named by the sub claim alone.
func authenticationConfiguration(issuer, audience string, ca []byte) ([]byte, error) {
	b, err := json.Marshal(map[string]any{
		"apiVersion": "apiserver.config.k8s.io/v1", "kind": "AuthenticationConfiguration",
		"jwt": []map[string]any{{
			"issuer": map[string]any{
				"url": issuer, "audiences": []string{audience}, "certificateAuthority": string(ca),
			},
			"claimMappings": map[string]any{"username": map[string]string{"claim": "sub", "prefix": ""}},
		}},
	})
	if err != nil {
		return nil, fmt.Errorf("the authentication configuration: %w", err)
	}
	return b, nil
}

// kubernetes starts the scenario's Kubernetes control plane, whose JWT
// authenticator trusts the issuer for audience, after the scenario's
// names resolve. It keeps the API server's URL a run dials as
// kubernetes.url and its certificate authority, base64-encoded, as
// kubernetes.ca.
func (r *relyingPartySteps) kubernetes(ctx context.Context, audience string) error {
	front, err := r.issuer()
	if err != nil {
		return err
	}
	config, err := authenticationConfiguration(front.URL, r.w.Resolve(audience), front.CA)
	if err != nil {
		return err
	}
	r.cluster, err = deps.StartKubernetesAPI(ctx, config)
	if err != nil {
		return err //nolint:wrapcheck // names the container
	}
	rest, err := clientcmd.RESTConfigFromKubeConfig(r.cluster.Kubeconfig)
	if err != nil {
		return fmt.Errorf("%w: the control plane's kubeconfig: %w", harness.ErrStep, err)
	}
	r.kubeCA = rest.CAData
	if r.core, err = corev1client.NewForConfig(rest); err != nil {
		return fmt.Errorf("the Kubernetes client: %w", err)
	}
	if r.rbac, err = rbacv1client.NewForConfig(rest); err != nil {
		return fmt.Errorf("the Kubernetes client: %w", err)
	}
	r.w.IDs["kubernetes.url"] = r.cluster.Endpoint
	r.w.IDs["kubernetes.ca"] = base64.StdEncoding.EncodeToString(r.kubeCA)
	r.w.HostPorts = append(r.w.HostPorts, r.cluster.Port)
	return nil
}

func (r *relyingPartySteps) started() error {
	if r.cluster == nil || r.core == nil {
		return fmt.Errorf("%w: no Kubernetes API server in this scenario", harness.ErrStep)
	}
	return nil
}

// kubeNamespace is the namespace the scenario's ConfigMaps live in.
const kubeNamespace = "default"

// configMap creates the ConfigMap name holding value under the key value.
func (r *relyingPartySteps) configMap(ctx context.Context, name, value string) error {
	if err := r.started(); err != nil {
		return err
	}
	_, err := r.core.ConfigMaps(kubeNamespace).Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: kubeNamespace}, Data: map[string]string{"value": value},
	}, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("%w: create the ConfigMap %s: %w", harness.ErrStep, name, err)
	}
	return nil
}

// roleBinding grants the user, after the scenario's names resolve, get on
// the ConfigMap name alone, through a Role and a RoleBinding of its name.
func (r *relyingPartySteps) roleBinding(ctx context.Context, user, name string) error {
	if err := r.started(); err != nil {
		return err
	}
	role := "read-" + name
	_, err := r.rbac.Roles(kubeNamespace).Create(ctx, &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: role, Namespace: kubeNamespace},
		Rules: []rbacv1.PolicyRule{{
			APIGroups: []string{""}, Resources: []string{"configmaps"}, ResourceNames: []string{name}, Verbs: []string{"get"},
		}},
	}, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("%w: create the Role %s: %w", harness.ErrStep, role, err)
	}
	_, err = r.rbac.RoleBindings(kubeNamespace).Create(ctx, &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: role, Namespace: kubeNamespace},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: role},
		Subjects:   []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: rbacv1.UserKind, Name: r.w.Resolve(user)}},
	}, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("%w: create the RoleBinding %s: %w", harness.ErrStep, role, err)
	}
	return nil
}

// admitted waits until the API server's SelfSubjectReview of the kept
// token names user, after the scenario's names resolve: the JWT
// authenticator discovers its issuer in the background once the API
// server starts, and refuses every token until then.
func (r *relyingPartySteps) admitted(ctx context.Context, name, user string) error {
	if err := r.started(); err != nil {
		return err
	}
	raw, err := r.token(name)
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(r.kubeCA)
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
	}}
	user = r.w.Resolve(user)
	var got string
	//nolint:wrapcheck // names what it waited for
	return deps.Eventually(ctx, "the Kubernetes API server to admit the token "+name+" as "+user,
		func(ctx context.Context) (bool, error) {
			got, err = r.review(ctx, client, raw)
			return got == user, err
		})
}

// review is the user the API server's SelfSubjectReview names for a
// token, or "" when it refuses the token.
func (r *relyingPartySteps) review(ctx context.Context, client *http.Client, raw string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		r.cluster.Endpoint+"/apis/authentication.k8s.io/v1/selfsubjectreviews",
		strings.NewReader(`{"apiVersion":"authentication.k8s.io/v1","kind":"SelfSubjectReview"}`))
	if err != nil {
		return "", fmt.Errorf("the review: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+raw)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("the review: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusUnauthorized {
		return "", nil
	}
	var review struct {
		Status struct {
			UserInfo struct {
				Username string `json:"username"`
			} `json:"userInfo"`
		} `json:"status"`
	}
	if resp.StatusCode != http.StatusCreated || json.Unmarshal(b, &review) != nil {
		return "", fmt.Errorf("%w: the review answered %d %s", harness.ErrStep, resp.StatusCode, b)
	}
	return review.Status.UserInfo.Username, nil
}

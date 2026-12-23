package pool

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

var _ workersapi.PoolIdentities = (*Service)(nil)

// maxIdentityClaim is the longest issuer or subject an identity may name,
// the most a federated identity credential's issuer and subject hold in
// Microsoft Graph.
const maxIdentityClaim = 600

// The subjects each provider's tokens carry: a managed identity's object
// ID, a GUID, a Google service account's unique ID, a run of decimal
// numerals, an IAM role's ARN in any partition, which STS's outbound
// identity federation names a role's session by, and a Kubernetes service
// account under its namespace, a DNS label and a DNS subdomain.
var (
	objectID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	uniqueID = regexp.MustCompile(`^[0-9]{1,64}$`)
	roleARN  = regexp.MustCompile(`^arn:aws[\w-]*:iam::\d{12}:role/[\w+=,.@/-]+$`)

	serviceAccount = regexp.MustCompile(`^system:serviceaccount:[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?:` +
		`[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?(\.[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)*$`)
)

// checkIdentity refuses each part of id, the identity a pool declares, a
// federated identity credential could not trust.
func checkIdentity(id workersapi.WorkerIdentity) []kernel.FieldError {
	var errs []kernel.FieldError
	add := func(field, reason, msg string) {
		errs = append(errs, kernel.FieldError{Pointer: "/identity/" + field, Reason: reason, Message: msg})
	}
	if u, err := url.Parse(id.Issuer); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" ||
		len(id.Issuer) > maxIdentityClaim {
		add("issuer", kernel.ReasonFormat, "The issuer is the http or https URL the identity's tokens name as iss.")
	}
	switch id.Provider {
	case workersapi.IdentityAzureManaged:
		if !objectID.MatchString(id.Subject) {
			add("subject", kernel.ReasonFormat, "A managed identity's subject is its object ID, a GUID.")
		}
	case workersapi.IdentityGCPServiceAccount:
		if !uniqueID.MatchString(id.Subject) {
			add("subject", kernel.ReasonFormat, "A service account's subject is its unique ID, a run of decimal numerals.")
		}
	case workersapi.IdentityAWSRole:
		if !roleARN.MatchString(id.Subject) {
			add("subject", kernel.ReasonFormat, "An IAM role's subject is its ARN, arn:aws:iam::<account>:role/<name>.")
		}
	case workersapi.IdentityKubernetesServiceAccount:
		if !serviceAccount.MatchString(id.Subject) {
			add("subject", kernel.ReasonFormat, "A Kubernetes service account's subject is system:serviceaccount:<namespace>:<name>.")
		}
	default:
		add("provider", kernel.ReasonFormat, "The provider is AZURE_MANAGED_IDENTITY, GCP_SERVICE_ACCOUNT, AWS_IAM_ROLE or KUBERNETES_SERVICE_ACCOUNT.")
	}
	return errs
}

// normalIdentity is id with a managed identity's object ID in lower case,
// as Entra writes it in a token's sub, which a federated credential
// matches exactly; nil for nil.
func normalIdentity(id *workersapi.WorkerIdentity) *workersapi.WorkerIdentity {
	if id == nil {
		return nil
	}
	out := *id
	if out.Provider == workersapi.IdentityAzureManaged {
		out.Subject = strings.ToLower(out.Subject)
	}
	return &out
}

// PoolIdentities answers the name and declared identity of each of acct's
// pools among ids; a pool the account lacks is absent.
func (s *Service) PoolIdentities(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID]workersapi.PoolIdentity, error) {
	out := make(map[kernel.ULID]workersapi.PoolIdentity, len(ids))
	for _, id := range ids {
		if _, ok := out[id]; ok {
			continue
		}
		p, err := s.store.Get(ctx, acct, id, false)
		if errors.Is(err, ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err //nolint:wrapcheck // the store names the read
		}
		out[id] = workersapi.PoolIdentity{ID: p.ID, Name: p.Name, Identity: normalIdentity(p.Identity)}
	}
	return out, nil
}

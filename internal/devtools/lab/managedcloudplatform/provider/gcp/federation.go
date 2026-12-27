package gcp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// ServerPrincipal is provider.ServerPrincipalOf.
func (*Provider) ServerPrincipal(_ context.Context, d provider.Deployment, targetCloud string) (provider.TrustedPrincipal, error) {
	return provider.ServerPrincipalOf(d, targetCloud) //nolint:wrapcheck // the helper names the missing value
}

// WorkerPrincipal is provider.WorkerPrincipalOf.
func (*Provider) WorkerPrincipal(_ context.Context, w deployment.WorkerHosting, target provider.Target) (provider.TrustedPrincipal, error) {
	return provider.WorkerPrincipalOf(w, target) //nolint:wrapcheck // the helper names the missing value
}

// auditServices are the services whose Data Access audit logs the
// federation project keeps: a token exchanged at the Security Token
// Service, a service account impersonated through IAM Credentials, and an
// object read from Cloud Storage. The project holds nothing but the
// relying parties, so every such entry is a relying party's use.
var auditServices = []string{"sts.googleapis.com", "iamcredentials.googleapis.com", "storage.googleapis.com"}

// AuditRecords reads the federation project's Data Access audit log
// entries of auditServices since since through gcloud logging read, and
// keeps each granted call of one of runs: an identifier the caller's
// principal subject or email carries, such as the stack a token's subject
// names, or the locator of the object it read, since the service account a
// server or a launcher acts as names neither its run nor its stack. A call
// by an account of the hosting project is none: those are the job's own.
func (p *Provider) AuditRecords(ctx context.Context, ids provider.Identifiers, since time.Time, runs []string) ([]provider.AuditRecord, error) {
	project := ids[FederationProjectIDKey]
	if project == "" {
		return nil, fmt.Errorf("%w: the gcp identifiers name no %s", provider.ErrIdentifiers, FederationProjectIDKey)
	}
	services := make([]string, 0, len(auditServices))
	for _, s := range auditServices {
		services = append(services, fmt.Sprintf("%q", s))
	}
	filter := fmt.Sprintf(`logName="projects/%s/logs/cloudaudit.googleapis.com%%2Fdata_access" AND protoPayload.serviceName=(%s) AND timestamp>=%q`,
		project, strings.Join(services, " OR "), since.UTC().Format(time.RFC3339))
	var entries []struct {
		Timestamp    time.Time `json:"timestamp"`
		ProtoPayload struct {
			MethodName   string `json:"methodName"`
			ResourceName string `json:"resourceName"`
			Status       struct {
				Code int `json:"code"`
			} `json:"status"`
			AuthenticationInfo struct {
				PrincipalEmail   string `json:"principalEmail"`
				PrincipalSubject string `json:"principalSubject"`
			} `json:"authenticationInfo"`
		} `json:"protoPayload"`
	}
	if err := p.gcloud(ctx, &entries, "logging", "read", filter, "--project", project, "--order", "asc"); err != nil {
		return nil, err
	}
	own := "@" + ids[ProjectIDKey] + ".iam.gserviceaccount.com"
	var out []provider.AuditRecord
	for _, e := range entries {
		// A refused call names the same caller as a granted one.
		if e.ProtoPayload.Status.Code != 0 {
			continue
		}
		caller := e.ProtoPayload.AuthenticationInfo
		if strings.HasSuffix(caller.PrincipalEmail, own) {
			continue
		}
		object := objectPath(e.ProtoPayload.ResourceName)
		principal := caller.PrincipalSubject
		if principal == "" {
			principal = caller.PrincipalEmail
		}
		for _, run := range runs {
			if run != "" && (strings.Contains(caller.PrincipalSubject, run) || strings.Contains(caller.PrincipalEmail, run) ||
				object != "" && strings.Contains(run, object)) {
				out = append(out, provider.AuditRecord{Run: run, Event: e.ProtoPayload.MethodName, Principal: principal, Time: e.Timestamp})
				break
			}
		}
	}
	return out, nil
}

// objectPath is the part of a locator, the JSON API's URL of an object,
// that names the object an audit entry's resource name does; empty when the
// resource is no object.
func objectPath(resource string) string {
	bucket, object, ok := strings.Cut(strings.TrimPrefix(resource, "projects/_/buckets/"), "/objects/")
	if !ok {
		return ""
	}
	return "/b/" + bucket + "/o/" + object + "?"
}

// RelyingPartyVariables are the gcp relying-party root's project and its
// number: the federation project, apart from the lab project's
// identities, which the inputs name only for a run that applies the root.
func (*Provider) RelyingPartyVariables(ids provider.Identifiers) (map[string]any, error) {
	if ids[FederationProjectIDKey] == "" || ids[FederationProjectNumberKey] == "" {
		return nil, fmt.Errorf("gcp: %w: the relying parties need %s and %s",
			provider.ErrIdentifiers, FederationProjectIDKey, FederationProjectNumberKey)
	}
	return map[string]any{"project_id": ids[FederationProjectIDKey], "project_number": ids[FederationProjectNumberKey]}, nil
}

package inputs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Top-level keys of an inputs file that carry the server's and the
// launchers' identities: what the cloud's workers-identity root outputs as
// server_inputs and launcher_inputs.
const (
	keyServerIdentity   = "serverIdentity"
	keyServerTrust      = "serverTrust"
	keyLauncherIdentity = "launcherIdentity"
	// keyGrantPrincipal is what azure's workers-identity root outputs as
	// grant_inputs.
	keyGrantPrincipal = "grantPrincipal"
)

// The clouds whose inputs carry a server identity and trust.
const (
	CloudAWS   = "aws"
	CloudAzure = "azure"
	CloudGCP   = "gcp"
)

// ServerIdentity is the stable identity the server of the cloud's hosting
// environment runs as, which the other clouds' one-time roots trust. Each
// cloud fills its own fields; an absent field is empty.
type ServerIdentity struct {
	// RoleName and RoleARN are aws's server role.
	RoleName string `json:"roleName,omitempty"`
	RoleARN  string `json:"roleArn,omitempty"`
	// ID, ClientID and PrincipalID are azure's server identity: its
	// resource ID, its client ID and its service principal's object ID.
	ID          string `json:"id,omitempty"`
	ClientID    string `json:"clientId,omitempty"`
	PrincipalID string `json:"principalId,omitempty"`
	// ServiceAccount is gcp's platform service account's e-mail address.
	ServiceAccount string `json:"serviceAccount,omitempty"`
}

// ServerTrust is what the cloud's one-time root offers the servers of the
// other two hosting environments. Each cloud fills its own fields; an
// absent field is empty.
type ServerTrust struct {
	// RoleARNs are aws's roles the azure- and gcp-hosted servers assume,
	// by hosting environment; WebIdentityIssuer is the account's outbound
	// identity federation issuer.
	RoleARNs          ByHost `json:"roleArns,omitzero"`
	WebIdentityIssuer string `json:"webIdentityIssuer,omitempty"`
	// TenantID is azure's tenant, and OperatorApplicationClientID the
	// Entra application every hosting environment's server signs in as.
	TenantID                    string `json:"tenantId,omitempty"`
	OperatorApplicationClientID string `json:"operatorApplicationClientId,omitempty"`
	// Project is gcp's lab project, which holds the servers pool;
	// IntegrationProject the project every server creates Google Cloud
	// integrations' service accounts in, its cloud.gcp.project;
	// InstallationServiceAccount the service account the aws- and
	// azure-hosted servers impersonate, their cloud.gcp.service_account;
	// and ServerProviders the workload identity pool providers that admit
	// those servers, by hosting environment, as full resource names.
	Project                    string `json:"project,omitempty"`
	IntegrationProject         string `json:"integrationProject,omitempty"`
	InstallationServiceAccount string `json:"installationServiceAccount,omitempty"`
	ServerProviders            ByHost `json:"serverProviders,omitzero"`
}

// ByHost is a value for each other hosting environment.
type ByHost struct {
	AWS   string `json:"aws,omitempty"`
	Azure string `json:"azure,omitempty"`
	GCP   string `json:"gcp,omitempty"`
}

// field is one string of a server key: its path below the key, the cloud
// that takes it, where Parse stores it and the form it must have.
type field struct {
	key, path, cloud string
	value            func(c *Cloud) *string
	form             *regexp.Regexp
}

var (
	guid       = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	roleARN    = regexp.MustCompile(`^arn:aws[a-z-]*:iam::[0-9]{12}:role/([A-Za-z0-9+=,.@_-]+/)*[A-Za-z0-9+=,.@_-]{1,64}$`)
	roleName   = regexp.MustCompile(`^[A-Za-z0-9+=,.@_-]{1,64}$`)
	stsIssuer  = regexp.MustCompile(`^https://[a-z0-9-]+\.tokens\.sts\.global\.api\.aws$`)
	identityID = regexp.MustCompile(
		`^/subscriptions/[0-9a-f-]{36}/resourceGroups/[A-Za-z0-9._()-]{1,90}/providers/Microsoft\.ManagedIdentity/userAssignedIdentities/[A-Za-z0-9_-]{3,128}$`,
	)
	accountEmail   = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]@[a-z][a-z0-9-]{4,28}[a-z0-9]\.iam\.gserviceaccount\.com$`)
	gcpProject     = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	poolProvider   = regexp.MustCompile(`^projects/[0-9]+/locations/global/workloadIdentityPools/[a-z0-9-]{4,32}/providers/[a-z0-9-]{4,32}$`)
	uniqueID       = regexp.MustCompile(`^[0-9]{21}$`)
	identityFields = []field{
		{keyServerIdentity, "roleName", CloudAWS, func(c *Cloud) *string { return &c.ServerIdentity.RoleName }, roleName},
		{keyServerIdentity, "roleArn", CloudAWS, func(c *Cloud) *string { return &c.ServerIdentity.RoleARN }, roleARN},
		{keyServerTrust, "roleArns.azure", CloudAWS, func(c *Cloud) *string { return &c.ServerTrust.RoleARNs.Azure }, roleARN},
		{keyServerTrust, "roleArns.gcp", CloudAWS, func(c *Cloud) *string { return &c.ServerTrust.RoleARNs.GCP }, roleARN},
		{keyServerTrust, "webIdentityIssuer", CloudAWS, func(c *Cloud) *string { return &c.ServerTrust.WebIdentityIssuer }, stsIssuer},
		{keyServerIdentity, "id", CloudAzure, func(c *Cloud) *string { return &c.ServerIdentity.ID }, identityID},
		{keyServerIdentity, "clientId", CloudAzure, func(c *Cloud) *string { return &c.ServerIdentity.ClientID }, guid},
		{keyServerIdentity, "principalId", CloudAzure, func(c *Cloud) *string { return &c.ServerIdentity.PrincipalID }, guid},
		{keyServerTrust, "tenantId", CloudAzure, func(c *Cloud) *string { return &c.ServerTrust.TenantID }, guid},
		{
			keyServerTrust, "operatorApplicationClientId", CloudAzure,
			func(c *Cloud) *string { return &c.ServerTrust.OperatorApplicationClientID }, guid,
		},
		{keyServerIdentity, "serviceAccount", CloudGCP, func(c *Cloud) *string { return &c.ServerIdentity.ServiceAccount }, accountEmail},
		{keyServerTrust, "project", CloudGCP, func(c *Cloud) *string { return &c.ServerTrust.Project }, gcpProject},
		{keyServerTrust, "integrationProject", CloudGCP, func(c *Cloud) *string { return &c.ServerTrust.IntegrationProject }, gcpProject},
		{
			keyServerTrust, "installationServiceAccount", CloudGCP,
			func(c *Cloud) *string { return &c.ServerTrust.InstallationServiceAccount }, accountEmail,
		},
		{keyServerTrust, "serverProviders.aws", CloudGCP, func(c *Cloud) *string { return &c.ServerTrust.ServerProviders.AWS }, poolProvider},
		{keyServerTrust, "serverProviders.azure", CloudGCP, func(c *Cloud) *string { return &c.ServerTrust.ServerProviders.Azure }, poolProvider},
		{keyLauncherIdentity, "roleName", CloudAWS, func(c *Cloud) *string { return &c.LauncherIdentity.RoleName }, roleName},
		{keyLauncherIdentity, "roleArn", CloudAWS, func(c *Cloud) *string { return &c.LauncherIdentity.RoleARN }, roleARN},
		{keyLauncherIdentity, "hostRoleArns.azure", CloudAWS, func(c *Cloud) *string { return &c.LauncherIdentity.HostRoleARNs.Azure }, roleARN},
		{keyLauncherIdentity, "hostRoleArns.gcp", CloudAWS, func(c *Cloud) *string { return &c.LauncherIdentity.HostRoleARNs.GCP }, roleARN},
		{keyLauncherIdentity, "id", CloudAzure, func(c *Cloud) *string { return &c.LauncherIdentity.ID }, identityID},
		{keyLauncherIdentity, "clientId", CloudAzure, func(c *Cloud) *string { return &c.LauncherIdentity.ClientID }, guid},
		{keyLauncherIdentity, "principalId", CloudAzure, func(c *Cloud) *string { return &c.LauncherIdentity.PrincipalID }, guid},
		{keyLauncherIdentity, "serviceAccount", CloudGCP, func(c *Cloud) *string { return &c.LauncherIdentity.ServiceAccount }, accountEmail},
		{keyLauncherIdentity, "uniqueId", CloudGCP, func(c *Cloud) *string { return &c.LauncherIdentity.UniqueID }, uniqueID},
		{keyGrantPrincipal, "clientId", CloudAzure, func(c *Cloud) *string { return &c.GrantPrincipal.ClientID }, guid},
	}
)

// identities reads the serverIdentity, serverTrust, launcherIdentity and
// grantPrincipal keys of top, when present: objects of exactly the fields
// identityFields gives the cloud, each a string of its form or null, which
// is absent.
func (c *Cloud) identities(top map[string]json.RawMessage, where string) error {
	for _, key := range []string{keyServerIdentity, keyServerTrust, keyLauncherIdentity, keyGrantPrincipal} {
		raw, ok := top[key]
		if !ok {
			continue
		}
		var fields []field
		var takers []string
		for _, f := range identityFields {
			if f.key == key && f.cloud == c.Cloud {
				fields = append(fields, f)
			}
			if f.key == key && !slices.Contains(takers, f.cloud) {
				takers = append(takers, f.cloud)
			}
		}
		if len(fields) == 0 {
			return invalid(where, key+" is for the "+inputsOf(takers)+" alone")
		}
		values := map[string]*string{}
		if problem := flatten(raw, "", values); problem != "" {
			return invalid(where, fmt.Sprintf("%s must be an object of strings: %s", key, problem))
		}
		var unknown []string
		for path := range values {
			if !slices.ContainsFunc(fields, func(f field) bool { return f.path == path }) {
				unknown = append(unknown, key+"."+path)
			}
		}
		if len(unknown) > 0 {
			slices.Sort(unknown)
			return invalid(where, strings.Join(unknown, ", ")+" is not a field of "+key)
		}
		for _, f := range fields {
			v := values[f.path]
			if v == nil {
				continue
			}
			if !f.form.MatchString(*v) {
				return invalid(where, fmt.Sprintf("%s.%s is malformed", key, f.path))
			}
			*f.value(c) = *v
		}
	}
	if c.ServerIdentity.RoleName != "" && c.ServerIdentity.RoleARN != "" &&
		!strings.HasSuffix(c.ServerIdentity.RoleARN, "/"+c.ServerIdentity.RoleName) {
		return invalid(where, "serverIdentity.roleArn names another role than serverIdentity.roleName")
	}
	if c.LauncherIdentity.RoleName != "" && c.LauncherIdentity.RoleARN != "" &&
		!strings.HasSuffix(c.LauncherIdentity.RoleARN, "/"+c.LauncherIdentity.RoleName) {
		return invalid(where, "launcherIdentity.roleArn names another role than launcherIdentity.roleName")
	}
	return nil
}

// flatten records every string or null leaf of the JSON object raw in
// out by its dotted path below prefix. Any other value is the problem it
// returns; an empty problem is none.
func flatten(raw json.RawMessage, prefix string, out map[string]*string) string {
	var object map[string]json.RawMessage
	if err := decodeObject(raw, &object); err != nil || object == nil {
		return at(prefix) + "not an object"
	}
	for k, v := range object {
		path := prefix + k
		switch t := bytes.TrimSpace(v); {
		case string(t) == "null":
			out[path] = nil
		case len(t) > 0 && t[0] == '{':
			if problem := flatten(v, path+".", out); problem != "" {
				return problem
			}
		default:
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return path + " is not a string"
			}
			out[path] = &s
		}
	}
	return ""
}

// at names the object below prefix in a problem.
func at(prefix string) string {
	if prefix == "" {
		return ""
	}
	return strings.TrimSuffix(prefix, ".") + " is "
}

// Clouds are a run's inputs, by cloud.
type Clouds map[string]Cloud

// Server is what the hosting root of a hosting environment takes to run
// its server as the hosting cloud's stable identity and to sign in to the
// three clouds as it: task_role_name, identity_id and cloud_identity.
type Server struct {
	// TaskRoleName is aws's server role, on an aws hosting environment.
	TaskRoleName string
	// IdentityID is azure's server identity, on an azure hosting
	// environment.
	IdentityID string
	// CloudIdentity is the server's cloud.aws, cloud.azure and cloud.gcp,
	// by cloud: each section whose values are all present.
	CloudIdentity map[string]map[string]string
}

// Variables are the hosting root variables s sets: each that has a
// value.
func (s Server) Variables() map[string]any {
	v := map[string]any{}
	if s.TaskRoleName != "" {
		v["task_role_name"] = s.TaskRoleName
	}
	if s.IdentityID != "" {
		v["identity_id"] = s.IdentityID
	}
	if len(s.CloudIdentity) > 0 {
		v["cloud_identity"] = s.CloudIdentity
	}
	return v
}

// value is one value of a hosting environment's server row: the inputs
// file and key it comes from, and what that key holds.
type value struct {
	cloud, key, value string
}

// row is the hosting environment's server values: the hosting root
// variable, or cloud_identity section, each sets, with its literal
// settings, and the values it reads from the inputs.
type row struct {
	variable string
	literal  map[string]string
	values   map[string]value
}

// rows builds hosting's server row from c.
func (c Clouds) rows(hosting string) ([]row, error) {
	get := func(cloud, key string, read func(Cloud) string) value {
		return value{cloud: cloud, key: key, value: read(c[cloud])}
	}
	tenant := get(CloudAzure, "serverTrust.tenantId", func(in Cloud) string { return in.ServerTrust.TenantID })
	operator := get(CloudAzure, "serverTrust.operatorApplicationClientId", func(in Cloud) string { return in.ServerTrust.OperatorApplicationClientID })
	project := get(CloudGCP, "serverTrust.integrationProject", func(in Cloud) string { return in.ServerTrust.IntegrationProject })
	installation := get(CloudGCP, "serverTrust.installationServiceAccount", func(in Cloud) string { return in.ServerTrust.InstallationServiceAccount })
	switch hosting {
	case CloudAWS:
		role := get(CloudAWS, "serverIdentity.roleName", func(in Cloud) string { return in.ServerIdentity.RoleName })
		return []row{
			{variable: "task_role_name", values: map[string]value{"": role}},
			{variable: CloudAWS, literal: map[string]string{"identity": "default"}, values: map[string]value{"": role}},
			{variable: CloudAzure, literal: map[string]string{"identity": CloudAWS}, values: map[string]value{"tenant_id": tenant, "client_id": operator}},
			{variable: CloudGCP, literal: map[string]string{"identity": CloudAWS}, values: map[string]value{
				"project": project, "service_account": installation,
				"workload_identity_provider": get(CloudGCP, "serverTrust.serverProviders.aws", func(in Cloud) string { return in.ServerTrust.ServerProviders.AWS }),
			}},
		}, nil
	case CloudAzure:
		return []row{
			{variable: "identity_id", values: map[string]value{"": get(CloudAzure, "serverIdentity.id", func(in Cloud) string { return in.ServerIdentity.ID })}},
			{variable: CloudAWS, literal: map[string]string{"identity": CloudAzure}, values: map[string]value{
				"role_arn": get(CloudAWS, "serverTrust.roleArns.azure", func(in Cloud) string { return in.ServerTrust.RoleARNs.Azure }),
				"audience": operator,
			}},
			{variable: CloudAzure, literal: map[string]string{"identity": CloudAzure}, values: map[string]value{"tenant_id": tenant, "client_id": operator}},
			{variable: CloudGCP, literal: map[string]string{"identity": CloudAzure}, values: map[string]value{
				"project": project, "service_account": installation, "audience": operator,
				"workload_identity_provider": get(CloudGCP, "serverTrust.serverProviders.azure", func(in Cloud) string { return in.ServerTrust.ServerProviders.Azure }),
			}},
		}, nil
	case CloudGCP:
		return []row{
			{variable: CloudAWS, literal: map[string]string{"identity": CloudGCP}, values: map[string]value{
				"role_arn": get(CloudAWS, "serverTrust.roleArns.gcp", func(in Cloud) string { return in.ServerTrust.RoleARNs.GCP }),
			}},
			{variable: CloudAzure, literal: map[string]string{"identity": CloudGCP}, values: map[string]value{"tenant_id": tenant, "client_id": operator}},
			{variable: CloudGCP, literal: map[string]string{"identity": "default"}, values: map[string]value{"project": project}},
		}, nil
	}
	return nil, fmt.Errorf("%w: %s is not a hosting environment of a server identity", ErrInputs, hosting)
}

// Server is hosting's server row: the hosting root's server identity,
// and each cloud_identity section whose values the inputs all hold. A
// section or variable with a value missing is left out, so a run whose
// inputs carry no server identity runs as its own per-run identity.
func (c Clouds) Server(hosting string) (Server, error) {
	rows, err := c.rows(hosting)
	if err != nil {
		return Server{}, err
	}
	s := Server{CloudIdentity: map[string]map[string]string{}}
	for _, r := range rows {
		if !complete(r) {
			continue
		}
		switch r.variable {
		case "task_role_name":
			s.TaskRoleName = r.values[""].value
		case "identity_id":
			s.IdentityID = r.values[""].value
		default:
			section := map[string]string{}
			for k, v := range r.literal {
				section[k] = v
			}
			for k, v := range r.values {
				if k != "" {
					section[k] = v.value
				}
			}
			s.CloudIdentity[r.variable] = section
		}
	}
	if len(s.CloudIdentity) == 0 {
		s.CloudIdentity = nil
	}
	return s, nil
}

func complete(r row) bool {
	for _, v := range r.values {
		if v.value == "" {
			return false
		}
	}
	return true
}

// Missing are the inputs keys hosting's server row needs and c does not
// hold, sorted, each as "<cloud>: <key>", and "<cloud>: the inputs file"
// for a cloud c has no inputs of.
func (c Clouds) Missing(hosting string) ([]string, error) {
	rows, err := c.rows(hosting)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range rows {
		for _, v := range r.values {
			key := v.key
			if _, ok := c[v.cloud]; !ok {
				key = "the inputs file"
			}
			if m := v.cloud + ": " + key; v.value == "" && !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// ServerPrincipalARN is the AWS principal the sessions of hosting's
// server come from, when targetCloud is aws: the server role on aws, and
// the role aws trusts the server identity or service account with on
// azure and gcp.
func (c Clouds) ServerPrincipalARN(hostingEnvironment, targetCloud string) (string, error) {
	if targetCloud != CloudAWS {
		return "", fmt.Errorf("%w: the server's principal is read for aws alone, not %s", ErrInputs, targetCloud)
	}
	aws := c[CloudAWS]
	var arn, key string
	switch hostingEnvironment {
	case CloudAWS:
		arn, key = aws.ServerIdentity.RoleARN, "serverIdentity.roleArn"
	case CloudAzure:
		arn, key = aws.ServerTrust.RoleARNs.Azure, "serverTrust.roleArns.azure"
	case CloudGCP:
		arn, key = aws.ServerTrust.RoleARNs.GCP, "serverTrust.roleArns.gcp"
	default:
		return "", fmt.Errorf("%w: %s is not a hosting environment of a server identity", ErrInputs, hostingEnvironment)
	}
	if arn == "" {
		return "", fmt.Errorf("%w: the inputs of aws hold no %s", ErrInputs, key)
	}
	return arn, nil
}

// ApplicationOwnerClientID is the client ID of the Entra principal that
// owns the applications hosting's server creates: the operator
// application on every hosting environment, which the server signs in
// as with its own identity's token.
func (c Clouds) ApplicationOwnerClientID(hostingEnvironment string) (string, error) {
	switch hostingEnvironment {
	case CloudAWS, CloudAzure, CloudGCP:
	default:
		return "", fmt.Errorf("%w: %s is not a hosting environment of a server identity", ErrInputs, hostingEnvironment)
	}
	id := c[CloudAzure].ServerTrust.OperatorApplicationClientID
	if id == "" {
		return "", fmt.Errorf("%w: the inputs of azure hold no serverTrust.operatorApplicationClientId", ErrInputs)
	}
	return id, nil
}

// GrantPrincipal is the Entra application a run's grant steps sign in as
// to consent to an Azure integration's application and assign it the
// reader role on its relying party, as a customer's administrator does:
// azure's grant_inputs. It owns no application.
type GrantPrincipal struct {
	ClientID string `json:"clientId,omitempty"`
}

// GrantClientID is the client ID of azure's grant principal.
func (c Clouds) GrantClientID() (string, error) {
	id := c[CloudAzure].GrantPrincipal.ClientID
	if id == "" {
		return "", fmt.Errorf("%w: the inputs of azure hold no %s.clientId", ErrInputs, keyGrantPrincipal)
	}
	return id, nil
}

// inputsOf names the inputs of clouds, in the order the identity fields
// list them: "the aws, azure and gcp inputs".
func inputsOf(clouds []string) string {
	if len(clouds) == 1 {
		return clouds[0] + " inputs"
	}
	return strings.Join(clouds[:len(clouds)-1], ", ") + " and " + clouds[len(clouds)-1] + " inputs"
}

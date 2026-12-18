package inputs

import (
	"fmt"
	"slices"
)

// LauncherIdentity is the stable identity the launchers of the cloud's
// worker pools run as, which the cloud's workers-identity root makes and
// outputs as launcher_inputs. Each cloud fills its own fields; an absent
// field is empty.
type LauncherIdentity struct {
	// RoleName and RoleARN are aws's launcher role, and HostRoleARNs the
	// roles the azure and gcp launchers assume, by worker pool cloud.
	RoleName     string `json:"roleName,omitempty"`
	RoleARN      string `json:"roleArn,omitempty"`
	HostRoleARNs ByHost `json:"hostRoleArns,omitzero"`
	// ID, ClientID and PrincipalID are azure's launcher identity: its
	// resource ID, its client ID and its service principal's object ID.
	ID          string `json:"id,omitempty"`
	ClientID    string `json:"clientId,omitempty"`
	PrincipalID string `json:"principalId,omitempty"`
	// ServiceAccount and UniqueID are gcp's launcher service account:
	// its e-mail address and its unique ID.
	ServiceAccount string `json:"serviceAccount,omitempty"`
	UniqueID       string `json:"uniqueId,omitempty"`
}

// launcherValues are the values of the launcher variable of cloud's
// worker pool deployment root, each with the inputs file and key it
// comes from.
func (c Clouds) launcherValues(cloud string) (map[string]value, error) {
	get := func(from, key string, read func(Cloud) string) value {
		return value{cloud: from, key: key, value: read(c[from])}
	}
	switch cloud {
	case CloudAWS:
		return map[string]value{
			"role_arn":            get(CloudAWS, "launcherIdentity.roleArn", func(in Cloud) string { return in.LauncherIdentity.RoleARN }),
			"web_identity_issuer": get(CloudAWS, "serverTrust.webIdentityIssuer", func(in Cloud) string { return in.ServerTrust.WebIdentityIssuer }),
		}, nil
	case CloudAzure:
		return map[string]value{
			"identity_id":  get(CloudAzure, "launcherIdentity.id", func(in Cloud) string { return in.LauncherIdentity.ID }),
			"client_id":    get(CloudAzure, "launcherIdentity.clientId", func(in Cloud) string { return in.LauncherIdentity.ClientID }),
			"principal_id": get(CloudAzure, "launcherIdentity.principalId", func(in Cloud) string { return in.LauncherIdentity.PrincipalID }),
			"aws_role_arn": get(CloudAWS, "launcherIdentity.hostRoleArns.azure", func(in Cloud) string { return in.LauncherIdentity.HostRoleARNs.Azure }),
			"aws_audience": get(CloudAzure, "serverTrust.operatorApplicationClientId", func(in Cloud) string {
				return in.ServerTrust.OperatorApplicationClientID
			}),
		}, nil
	case CloudGCP:
		return map[string]value{
			"service_account": get(CloudGCP, "launcherIdentity.serviceAccount", func(in Cloud) string { return in.LauncherIdentity.ServiceAccount }),
			"unique_id":       get(CloudGCP, "launcherIdentity.uniqueId", func(in Cloud) string { return in.LauncherIdentity.UniqueID }),
			"aws_role_arn":    get(CloudAWS, "launcherIdentity.hostRoleArns.gcp", func(in Cloud) string { return in.LauncherIdentity.HostRoleARNs.GCP }),
		}, nil
	}
	return nil, fmt.Errorf("%w: %s is not a worker pool cloud of a launcher identity", ErrInputs, cloud)
}

// Launcher is the launcher variable of cloud's worker pool deployment
// root: the launchers' identity and what they sign in to AWS with, or
// empty when the inputs do not hold all of it, so the launchers run with
// no cloud identity.
func (c Clouds) Launcher(cloud string) (map[string]string, error) {
	values, err := c.launcherValues(cloud)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for k, v := range values {
		if v.value == "" {
			return map[string]string{}, nil
		}
		out[k] = v.value
	}
	return out, nil
}

// LauncherMissing are the inputs keys cloud's launcher variable needs and
// c does not hold, sorted, each as "<cloud>: <key>", and "<cloud>: the
// inputs file" for a cloud c has no inputs of.
func (c Clouds) LauncherMissing(cloud string) ([]string, error) {
	values, err := c.launcherValues(cloud)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, v := range values {
		key := v.key
		if _, ok := c[v.cloud]; !ok {
			key = "the inputs file"
		}
		if m := v.cloud + ": " + key; v.value == "" && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	slices.Sort(out)
	return out, nil
}

// LauncherIdentityFields are the fields cloud's launcherIdentity takes,
// sorted, each by its dotted path below the key, as the inputs file
// spells it: what the cloud's workers-identity root outputs as
// launcher_inputs. A cloud that takes no launcherIdentity has none.
func LauncherIdentityFields(cloud string) []string {
	var out []string
	for _, f := range identityFields {
		if f.key == keyLauncherIdentity && f.cloud == cloud {
			out = append(out, f.path)
		}
	}
	slices.Sort(out)
	return out
}

package gcp

// RemoverPermissions are the permissions each deletable kind declares.
func RemoverPermissions() map[string][]string {
	out := make(map[string][]string, len(removers))
	for kind, r := range removers {
		out[kind] = r.permissions
	}
	return out
}

// ListPermissions are the permissions LabResources needs beyond the asset
// search.
func ListPermissions() []string { return labListPermissions }

// ReadbackIAMPermissions are the IAM listings Owned issues in the lab
// project.
func ReadbackIAMPermissions() []string { return readbackIAMPermissions }

// FederationKinds are the kinds of the federation project.
func FederationKinds() []string { return federationKinds }

// DrainPermissions are the permissions a node pool drain needs beyond
// reading its cluster.
func DrainPermissions() []string { return drainPermissions }

// IntegrationPermissions are the permissions the integration account
// sweep needs.
func IntegrationPermissions() []string { return integrationPermissions }

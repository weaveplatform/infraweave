package azure

// RemoverActions are the ARM actions each deletable kind declares.
func RemoverActions() map[string][]string {
	out := make(map[string][]string, len(removers))
	for kind, r := range removers {
		out[kind] = r.actions
	}
	return out
}

// ListActions are the ARM actions LabResources, the owner search and
// CustomRoles need.
func ListActions() []string { return labListActions }

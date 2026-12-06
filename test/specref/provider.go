package specref

// TerraformOperations records which GraphQL root fields each Terraform
// resource and data source calls. The provider declares its operations as
// struct tags (`graphql:"stackCreate(input: $input)"`) in the file that
// implements the resource, so the file name gives the Terraform type.
type TerraformOperations struct {
	Resources   map[string][]string `json:"resources"`
	DataSources map[string][]string `json:"dataSources"`
}

// RetainRootFields drops every recorded field that is not a root query or
// mutation of s, and resources left without operations.
func (t *TerraformOperations) RetainRootFields(s *Schema) {
	roots := map[string]bool{}
	for _, f := range s.Queries() {
		roots[f.Name] = true
	}
	for _, f := range s.Mutations() {
		roots[f.Name] = true
	}
	for _, m := range []map[string][]string{t.Resources, t.DataSources} {
		for k, fields := range m {
			kept := fields[:0]
			for _, f := range fields {
				if roots[f] {
					kept = append(kept, f)
				}
			}
			if len(kept) == 0 {
				delete(m, k)
			} else {
				m[k] = kept
			}
		}
	}
}

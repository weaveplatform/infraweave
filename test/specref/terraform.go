package specref

import "encoding/json"

// TerraformSchema is the Spacelift provider's schema as `terraform providers
// schema -json` reports it, reduced to the one provider and stripped of the
// description_kind noise.
type TerraformSchema struct {
	Resources   map[string]TFBlock `json:"resources"`
	DataSources map[string]TFBlock `json:"dataSources"`
}

type TFBlock struct {
	Description string                 `json:"description,omitempty"`
	Deprecated  bool                   `json:"deprecated,omitempty"`
	Attributes  map[string]TFAttribute `json:"attributes,omitempty"`
	BlockTypes  map[string]TFBlockType `json:"blockTypes,omitempty"`
}

type TFAttribute struct {
	Type        json.RawMessage `json:"type,omitempty"`
	Description string          `json:"description,omitempty"`
	Required    bool            `json:"required,omitempty"`
	Optional    bool            `json:"optional,omitempty"`
	Computed    bool            `json:"computed,omitempty"`
	Sensitive   bool            `json:"sensitive,omitempty"`
	Deprecated  bool            `json:"deprecated,omitempty"`
}

type TFBlockType struct {
	NestingMode string  `json:"nestingMode"`
	MinItems    int     `json:"minItems,omitempty"`
	MaxItems    int     `json:"maxItems,omitempty"`
	Block       TFBlock `json:"block"`
}

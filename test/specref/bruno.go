package specref

import "encoding/json"

// BrunoOperation is one request from the collection, reduced to what the
// reference needs. The committed inventory holds these, not the .bru files.
type BrunoOperation struct {
	Path       string          `json:"path"`
	Folder     string          `json:"folder"`
	Subfolder  string          `json:"subfolder,omitempty"`
	Name       string          `json:"name"`
	Operation  string          `json:"operation"`
	RootFields []string        `json:"rootFields"`
	Docs       string          `json:"docs,omitempty"`
	Variables  json.RawMessage `json:"variables,omitempty"`
}

// BrunoFolder is a collection folder; its docs describe the API area and
// become the OpenAPI tag description.
type BrunoFolder struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Docs string `json:"docs,omitempty"`
}

// BrunoInventory is the committed extract of the collection.
type BrunoInventory struct {
	Folders  []BrunoFolder    `json:"folders"`
	Requests []BrunoOperation `json:"requests"`
}

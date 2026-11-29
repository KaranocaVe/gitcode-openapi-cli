// Package catalog defines the generated command catalog embedded in the CLI.
package catalog

import (
	_ "embed"
	"encoding/json"
)

const (
	SourceURL = "https://gitcode.com/.well-known/openapi.json"
	APIOrigin = "https://api.gitcode.com"
)

//go:embed catalog.json
var embedded []byte

type Catalog struct {
	Source   string      `json:"source"`
	Digest   string      `json:"sha256"`
	Commands []Operation `json:"operations"`
}

type Operation struct {
	Name          string   `json:"name"`
	Version       string   `json:"version"`
	Method        string   `json:"method"`
	Path          string   `json:"path"`
	Short         string   `json:"short,omitempty"`
	Long          string   `json:"long,omitempty"`
	Deprecated    bool     `json:"deprecated,omitempty"`
	PathParams    []Param  `json:"path_params,omitempty"`
	QueryParams   []Param  `json:"query_params,omitempty"`
	HeaderParams  []Param  `json:"header_params,omitempty"`
	RequiredFlags []string `json:"required_flags,omitempty"`
	BodyMediaType string   `json:"body_media_type,omitempty"`
	BodyRequired  bool     `json:"body_required,omitempty"`
	MediaTypes    []string `json:"media_types,omitempty"`
}

type Param struct {
	Name        string `json:"name"`
	Option      string `json:"option"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type"`
	Explode     bool   `json:"explode,omitempty"`
}

func Embedded() (Catalog, error) {
	var catalog Catalog
	err := json.Unmarshal(embedded, &catalog)
	return catalog, err
}

// ReservedFlag is shared by the generator and the CLI's control flags.
func ReservedFlag(name string) bool {
	switch name {
	case "help", "account", "raw", "json", "include", "timeout", "header", "input", "form", "file", "content-type", "no-follow":
		return true
	default:
		return false
	}
}

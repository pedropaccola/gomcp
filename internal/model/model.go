package model

type Package struct {
	Path     string `json:"pkg_path"`
	Kind     string `json:"pkg_kind"`
	External bool   `json:"pkg_external"`

	Doc   string   `json:"pkg_doc,omitzero"`
	Files []string `json:"files,omitempty"`
}

type File struct {
	Pkg  string `json:"pkg_path"`
	Name string `json:"file_name"`

	Doc        string   `json:"file_doc,omitzero"`
	Directives []string `json:"file_directives,omitempty"`
	Ignored    *bool    `json:"build_ignored,omitempty"`
	Generated  *bool    `json:"generated,omitempty"`
}

type Symbol struct {
	Pkg  string `json:"pkg_path"`
	File string `json:"file_name"`
	Key  string `json:"symbol_key"`
	Kind string `json:"kind"`

	Source     string   `json:"source,omitzero"`
	Signature  string   `json:"signature,omitzero"`
	Methods    []Symbol `json:"methods,omitempty"`
	Directives []string `json:"directives,omitempty"`
	Ignored    *bool    `json:"build_ignored,omitempty"`
	Generated  *bool    `json:"generated,omitempty"`
}

type Diagnostic struct {
	Pkg  string `json:"pkg_path"`
	File string `json:"file_name,omitzero"`
	Key  string `json:"symbol_key,omitzero"`

	Kind    string `json:"kind"`
	Message string `json:"message"`
}

package newmodel

type TargetEntry struct {
	Target string `json:"target"`
}

type TargetEntries struct {
	Targets []string `json:"targets"`
}

type PackageEntryShort struct {
	TargetEntry
}

type PackageEntry struct {
	PackageEntryShort
	Error string `json:"error,omitzero"`
}

type FileEntryShort struct {
	TargetEntry
	FileAccess  string `json:"file_access,omitzero"`
	TypeChecked bool   `json:"type_checked"`
}

type FileEntry struct {
	FileEntryShort
	Docs       string   `json:"docs,omitzero"`
	Directives []string `json:"directives,omitempty"`
	Error      string   `json:"error,omitzero"`
}

type SymbolEntryShort struct {
	FileEntryShort
	SymbolKind      string `json:"symbol_kind"`
	SymbolSignature string `json:"symbol_signature"`
}

type SymbolEntry struct {
	SymbolEntryShort
	Source     string   `json:"source,omitzero"`
	Directives []string `json:"directives,omitempty"`
	Error      string   `json:"error,omitzero"`
}

// DiagnosticEntry is one problem located at a target: a package, file,
// or symbol. Resolved from its stored position. Carries no position of
// its own: the target names the declaration to fix.
type DiagnosticEntry struct {
	TargetEntry
	DiagKind string `json:"diag_kind"`
	Message  string `json:"message"`
}

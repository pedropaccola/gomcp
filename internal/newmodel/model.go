package newmodel

const (
	DiagUnknown DiagKind = "unknown"
	DiagList             = "list"
	DiagParse            = "parse"
	DiagType             = "type"
)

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
	TypeChecked *bool  `json:"type_checked,omitempty"`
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

// DiagKind classifies a diagnostic's origin.
type DiagKind string

// DiagnosticEntry is one problem located at a target — a package, file,
// or symbol — resolved on demand from its stored position, never
// cached. Likely reused by edit tools to report the diagnostics a
// mutation caused.
type DiagnosticEntry struct {
	TargetEntry
	DiagKind DiagKind `json:"diag_kind"`
	Message  string   `json:"message"`
}

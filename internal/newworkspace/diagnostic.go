package newworkspace

import (
	"errors"
	"go/scanner"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

// DiagKind classifies a problem report by its source in the load
// pipeline.
type DiagKind int

const (
	DiagUnknown DiagKind = iota
	DiagList
	DiagParse
	DiagType
)

func (dk DiagKind) String() string {
	names := map[DiagKind]string{
		DiagUnknown: "unknown",
		DiagList:    "list",
		DiagParse:   "parse",
		DiagType:    "type",
	}
	return names[dk]
}

// PackageDiagnostic reports a problem with a package as a whole: a
// build-configuration or list-level failure, or one propagated from a
// broken dependency. Carries no position, because nothing narrower than
// the package is known.
type PackageDiagnostic struct {
	Kind DiagKind
	Msg  string
}

// FileDiagnostic reports a problem positioned within one file: a parse
// or type-checking error with a real, resolved location.
type FileDiagnostic struct {
	Kind DiagKind
	Msg  string
	Line int
	Col  int
}

// Diagnostic is a problem report resolved to the narrowest target it can
// be attributed to.
type Diagnostic struct {
	Target Target
	Kind   DiagKind
	Msg    string
}

// diagKindOf translates a packages.ErrorKind into our own DiagKind
// vocabulary.
func diagKindOf(kind packages.ErrorKind) DiagKind {
	switch kind {
	case packages.ListError:
		return DiagList
	case packages.ParseError:
		return DiagParse
	case packages.TypeError:
		return DiagType
	default:
		return DiagUnknown
	}
}

// NewDiagnosticsFromPackageErrors classifies every one of errs: ListError/
// UnknownError describe the package as a whole and have no reliable
// position, returned directly as pkg; ParseError/TypeError always carry
// a real position, returned as files keyed by the absolute path of the
// file each one names.
func NewDiagnosticsFromPackageErrors(errs []packages.Error) (pkg []PackageDiagnostic, files map[string][]FileDiagnostic) {
	files = make(map[string][]FileDiagnostic)
	for _, e := range errs {
		kind := diagKindOf(e.Kind)
		if kind == DiagList || kind == DiagUnknown {
			pkg = append(pkg, PackageDiagnostic{Kind: kind, Msg: e.Msg})
			continue
		}
		path, line, col := parseErrorPos(e.Pos)
		files[path] = append(files[path], FileDiagnostic{
			Kind: kind,
			Msg:  e.Msg,
			Line: line,
			Col:  col,
		})
	}
	return pkg, files
}

// NewDiagnosticsFromParseErrors converts one file's own parse error
// (usually a scanner.ErrorList), into its FileDiagnostic entries.
func NewDiagnosticsFromParseErrors(err error) []FileDiagnostic {
	if errList, ok := errors.AsType[scanner.ErrorList](err); ok {
		diags := make([]FileDiagnostic, 0, len(errList))
		for _, e := range errList {
			diags = append(diags, FileDiagnostic{
				Kind: DiagParse,
				Msg:  e.Msg,
				Line: e.Pos.Line,
				Col:  e.Pos.Column,
			})
		}
		return diags
	}
	return []FileDiagnostic{{Kind: DiagParse, Msg: err.Error()}}
}

// parseErrorPos parses a packages.Error's own "file:line:col" (or
// "file:line", "-", or "") Pos string, splitting from the right so a
// file path that itself contains a colon still resolves correctly.
func parseErrorPos(pos string) (file string, line, col int) {
	if pos == "" || pos == "-" {
		return "", 0, 0
	}
	parts := strings.Split(pos, ":")
	if len(parts) < 2 {
		return pos, 0, 0
	}
	if c, err := strconv.Atoi(parts[len(parts)-1]); err == nil {
		if l, err := strconv.Atoi(parts[len(parts)-2]); err == nil {
			return strings.Join(parts[:len(parts)-2], ":"), l, c
		}
	}
	if l, err := strconv.Atoi(parts[len(parts)-1]); err == nil {
		return strings.Join(parts[:len(parts)-1], ":"), l, 0

	}
	return pos, 0, 0
}

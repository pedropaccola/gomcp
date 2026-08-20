package newworkspace

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

var (
	ErrMalformedTarget = errors.New("malformed target")
)

const (
	ScopePackage TargetScope = iota
	ScopeFile
	ScopeSymbol
)

type TargetScope int

// Target is a target string's address components, computed from its
// ImportPath. ImportPath is always populated. FileName, SymbolRecv,
// and SymbolName are "" when the target names no file, receiver or
// symbol portion respectively.
type Target struct {
	ImportPath string
	FileName   string
	SymbolRecv string
	SymbolName string
}

// RenderSymbol renders the full canonical target string for t. Up to
// the recv.symbol portion, if present. Full representation is:
// `ImportPath/FileName:SymbolRecv.SymbolName`, e.g.
// `fmt/format.go:fmt.writePadding`.
func (t Target) RenderSymbol() string {
	rendered := t.RenderFile()

	if t.SymbolName != "" {
		rendered += ":"
		if t.SymbolRecv != "" {
			rendered += t.SymbolRecv + "."
		}
		rendered += t.SymbolName
	}
	return rendered
}

// RenderPackage renders the canonical package target string for
// t. FileName and Symbol are stripped from the rendered target.
func (t Target) RenderPackage() string {
	return t.ImportPath
}

// RenderFile renders the canonical file target string for t.
// Symbol is stripped from the rendered target.
func (t Target) RenderFile() string {
	rendered := t.RenderPackage()

	if t.FileName != "" {
		rendered += "/" + t.FileName
	}
	return rendered
}

// ParseTarget parses an encoded target string to its address components.
// Fails only on malformed input. ImportPath always populated.
func ParseTarget(target string) (Target, error) {
	if target == "" {
		return Target{}, fmt.Errorf("%w: empty target", ErrMalformedTarget)
	}

	symbolRecv, symbolName := "", ""
	var ok bool
	if target, symbolName, ok = strings.Cut(target, ":"); ok {
		if pre, pos, found := strings.Cut(symbolName, "."); found {
			symbolRecv, symbolName = pre, pos
		}
	}

	importPath, fileName := target, ""
	if base := path.Base(target); strings.HasSuffix(base, ".go") {
		importPath = strings.TrimSuffix(target, "/"+base)
		if importPath == target {
			return Target{}, fmt.Errorf("%w: file target without a package", ErrMalformedTarget)
		}
		fileName = base
	} else {
		if symbolName != "" {
			return Target{}, fmt.Errorf("%w: symbol target without a file", ErrMalformedTarget)
		}
	}
	if importPath == "" {
		return Target{}, fmt.Errorf("%w: missing package", ErrMalformedTarget)
	}

	return Target{
		ImportPath: importPath,
		FileName:   fileName,
		SymbolRecv: symbolRecv,
		SymbolName: symbolName,
	}, nil
}

// ParseTargets parses a slice of targets via ParseTarget, returning a
// slice of fully resolved Target objects with an additional map containing
// all invalid targets with their corresponding errors.
func ParseTargets(targets []string) (valid []Target, invalid map[string]error) {
	invalidTargets := make(map[string]error)
	validTargets := make([]Target, 0, len(targets))
	for _, target := range targets {
		validTarget, err := ParseTarget(target)
		if err != nil {
			invalidTargets[target] = err
			continue
		}
		validTargets = append(validTargets, validTarget)
	}
	return validTargets, invalidTargets
}

func (t Target) Scope() TargetScope {
	if t.SymbolName != "" {
		return ScopeSymbol
	}
	if t.FileName != "" {
		return ScopeFile
	}
	return ScopePackage
}

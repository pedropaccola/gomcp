package newworkspace

import (
	"errors"
	"strings"
	"testing"
)

func TestParseTarget(t *testing.T) {
	tests := []struct {
		name    string
		target  string
		want    Target
		wantErr string // substring of the error message; "" means no error
	}{
		{
			name:   "internal package",
			target: "github.com/pedropaccola/gomcp/internal/newworkspace",
			want: Target{
				ImportPath: "github.com/pedropaccola/gomcp/internal/newworkspace",
			},
		},
		{
			name:   "stdlib package",
			target: "fmt",
			want: Target{
				ImportPath: "fmt",
			},
		},
		{
			name:   "external nested package",
			target: "golang.org/x/mod/modfile",
			want: Target{
				ImportPath: "golang.org/x/mod/modfile",
			},
		},
		{
			name:   "file, internal",
			target: "github.com/pedropaccola/gomcp/internal/newworkspace/target.go",
			want: Target{
				ImportPath: "github.com/pedropaccola/gomcp/internal/newworkspace",
				FileName:   "target.go",
			},
		},
		{
			name:   "file, stdlib",
			target: "fmt/print.go",
			want: Target{
				ImportPath: "fmt",
				FileName:   "print.go",
			},
		},
		{
			name:   "symbol, no receiver, external",
			target: "golang.org/x/mod/modfile/rule.go:Parse",
			want: Target{
				ImportPath: "golang.org/x/mod/modfile",
				FileName:   "rule.go",
				SymbolName: "Parse",
			},
		},
		{
			name:   "symbol, method, internal",
			target: "github.com/pedropaccola/gomcp/internal/newworkspace/target.go:Target.Scope",
			want: Target{
				ImportPath: "github.com/pedropaccola/gomcp/internal/newworkspace",
				FileName:   "target.go",
				SymbolRecv: "Target",
				SymbolName: "Scope",
			},
		},
		{name: "empty", target: "", wantErr: "empty target"},
		{name: "file without a package", target: "print.go", wantErr: "file target without a package"},
		{name: "just a colon", target: ":", wantErr: "missing package"},
		{name: "symbol without a file, package only", target: "fmt:Println", wantErr: "symbol target without a file"},
		{name: "symbol without a file, method", target: "github.com/pedropaccola/gomcp/internal/newworkspace:Target.Scope", wantErr: "symbol target without a file"},
		{name: "symbol without a file, external nested package", target: "golang.org/x/mod/modfile:Parse", wantErr: "symbol target without a file"},
		{name: "symbol without a file, empty package", target: ":Foo", wantErr: "symbol target without a file"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseTarget(tt.target)
			if tt.wantErr != "" {
				if !errors.Is(err, ErrMalformedTarget) {
					t.Fatalf("ParseTarget(%q) err = %v, want ErrMalformedTarget", tt.target, err)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ParseTarget(%q) err = %q, want to contain %q", tt.target, err.Error(), tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseTarget(%q): %v", tt.target, err)
			}
			if got != tt.want {
				t.Errorf("ParseTarget(%q) = %+v, want %+v", tt.target, got, tt.want)
			}
		})
	}
}

func TestParseTargets(t *testing.T) {
	valid, invalid := ParseTargets([]string{"github.com/pedropaccola/gomcp/internal/newworkspace", "", "fmt/print.go"})
	if len(valid) != 2 {
		t.Errorf("valid = %d, want 2", len(valid))
	}
	if len(invalid) != 1 {
		t.Errorf("invalid = %d, want 1", len(invalid))
	}
	if _, ok := invalid[""]; !ok {
		t.Errorf("invalid missing entry for empty target")
	}
}

func TestTargetRender(t *testing.T) {
	tests := []struct {
		name       string
		target     string
		wantPkg    string
		wantFile   string
		wantSymbol string
	}{
		{
			name:       "internal package",
			target:     "github.com/pedropaccola/gomcp/internal/newworkspace",
			wantPkg:    "github.com/pedropaccola/gomcp/internal/newworkspace",
			wantFile:   "github.com/pedropaccola/gomcp/internal/newworkspace",
			wantSymbol: "github.com/pedropaccola/gomcp/internal/newworkspace",
		},
		{
			name:       "stdlib file",
			target:     "fmt/print.go",
			wantPkg:    "fmt",
			wantFile:   "fmt/print.go",
			wantSymbol: "fmt/print.go",
		},
		{
			name:       "external symbol",
			target:     "golang.org/x/mod/modfile/rule.go:Parse",
			wantPkg:    "golang.org/x/mod/modfile",
			wantFile:   "golang.org/x/mod/modfile/rule.go",
			wantSymbol: "golang.org/x/mod/modfile/rule.go:Parse",
		},
		{
			name:       "internal method",
			target:     "github.com/pedropaccola/gomcp/internal/newworkspace/target.go:Target.Scope",
			wantPkg:    "github.com/pedropaccola/gomcp/internal/newworkspace",
			wantFile:   "github.com/pedropaccola/gomcp/internal/newworkspace/target.go",
			wantSymbol: "github.com/pedropaccola/gomcp/internal/newworkspace/target.go:Target.Scope",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tgt, err := ParseTarget(tt.target)
			if err != nil {
				t.Fatalf("ParseTarget(%q): %v", tt.target, err)
			}
			if got := tgt.RenderPackage(); got != tt.wantPkg {
				t.Errorf("RenderPackage() = %q, want %q", got, tt.wantPkg)
			}
			if got := tgt.RenderFile(); got != tt.wantFile {
				t.Errorf("RenderFile() = %q, want %q", got, tt.wantFile)
			}
			if got := tgt.RenderSymbol(); got != tt.wantSymbol {
				t.Errorf("RenderSymbol() = %q, want %q", got, tt.wantSymbol)
			}
		})
	}
}

func TestTargetScope(t *testing.T) {
	tests := []struct {
		name   string
		target string
		want   TargetScope
	}{
		{"stdlib package", "fmt", ScopePackage},
		{"internal package", "github.com/pedropaccola/gomcp/internal/newworkspace", ScopePackage},
		{"file", "fmt/print.go", ScopeFile},
		{"symbol", "golang.org/x/mod/modfile/rule.go:Parse", ScopeSymbol},
		{"method", "github.com/pedropaccola/gomcp/internal/newworkspace/target.go:Target.Scope", ScopeSymbol},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tgt, err := ParseTarget(tt.target)
			if err != nil {
				t.Fatalf("ParseTarget(%q): %v", tt.target, err)
			}
			if got := tgt.Scope(); got != tt.want {
				t.Errorf("Scope() = %v, want %v", got, tt.want)
			}
		})
	}
}

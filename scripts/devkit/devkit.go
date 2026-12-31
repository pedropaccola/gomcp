// Package devkit has the code that the dev scripts and the fitness tests share:
// the files of the repository, their sizes and the tools of the v2 server.
package devkit

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Git runs git in dir and gives its trimmed output. It drops the GIT_
// variables of the caller, so git acts on dir also inside a git hook.
func Git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "core.quotePath=false"}, args...)...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(variable string) bool {
		return strings.HasPrefix(variable, "GIT_")
	})
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// Root gives the root folder of the checkout that holds the current folder.
func Root() (string, error) {
	return Git(".", "rev-parse", "--show-toplevel")
}

// Files gives the sorted paths, from root, of the regular files that match
// pathspecs. It includes the files that git does not track yet and does not
// ignore.
func Files(root string, pathspecs ...string) ([]string, error) {
	out, err := Git(root, append([]string{"ls-files", "--cached", "--others", "--exclude-standard", "--"}, pathspecs...)...)
	if err != nil {
		return nil, err
	}
	return regularFiles(root, out), nil
}

// ChangedFiles gives the paths of Files that changed since the commit since.
func ChangedFiles(root, since string, pathspecs ...string) ([]string, error) {
	changed, err := Git(root, append([]string{"diff", "--name-only", since, "--"}, pathspecs...)...)
	if err != nil {
		return nil, err
	}
	untracked, err := Git(root, append([]string{"ls-files", "--others", "--exclude-standard", "--"}, pathspecs...)...)
	if err != nil {
		return nil, err
	}
	return regularFiles(root, changed+"\n"+untracked), nil
}

// regularFiles gives the sorted lines of listing that name a regular file
// below root: no symbolic link and no deleted file.
func regularFiles(root, listing string) []string {
	var paths []string
	for _, path := range strings.Split(listing, "\n") {
		if path == "" {
			continue
		}
		info, err := os.Lstat(filepath.Join(root, path))
		if err == nil && info.Mode().IsRegular() {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

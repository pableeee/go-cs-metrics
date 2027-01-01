package cmd

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// isGeneratedDemo reports whether a file is named like a demo the hydrator writes
// ("hydrated_..." in the replays folder, "hydrate_..." for ones made by hand), or an
// archive of one. Such a demo is rebuilt from an archive. It is not a recording, and
// storing it would add a second, degraded copy of a match.
func isGeneratedDemo(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	return strings.HasPrefix(name, "hydrated_") || strings.HasPrefix(name, "hydrate_")
}

// dropGenerated returns the paths found in a directory without the generated demos, and
// names each one it leaves out on w.
func dropGenerated(w io.Writer, paths []string) []string {
	var kept []string
	for _, p := range paths {
		if isGeneratedDemo(p) {
			fmt.Fprintf(w, "Skipping %s: a demo written by the hydrator, not a recording\n", filepath.Base(p))
			continue
		}
		kept = append(kept, p)
	}
	return kept
}

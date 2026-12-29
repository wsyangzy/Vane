package architecture

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

const modulePrefix = "github.com/wsyangzy/Vane/"

func forbiddenDependency(source, target string) bool {
	if !strings.HasPrefix(target, "internal/") {
		return false
	}
	parts := strings.Split(target, "/")
	if len(parts) < 2 {
		return false
	}
	if strings.HasPrefix(source, "internal/platform/") {
		switch parts[1] {
		case "app", "desktop", "providers", "pricing", "routing", "settings", "tracking":
			return true
		}
		return false
	}
	if strings.HasPrefix(source, "internal/providers/") {
		if parts[1] == "app" || parts[1] == "desktop" {
			return true
		}
		// chatbridge is the intentional common protocol adapter for both providers.
		if len(parts) >= 3 && parts[1] == "providers" && parts[2] != "chatbridge" {
			return strings.Split(source, "/")[2] != parts[2]
		}
	}
	return false
}

func TestInternalImportBoundaries(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate architecture tests")
	}
	root := filepath.Join(filepath.Dir(file), "../..")
	// Exact file/import pairs keep existing coupling visible without allowing growth.
	// Remove an exception when its dependency disappears. The stale check enforces this.
	exceptions := map[string]string{
		"internal/platform/middleware/logging.go -> internal/tracking":                           "Existing request logging adapter uses tracking context. Retire when moved to application wiring.",
		"internal/platform/middleware/monitoring.go -> internal/providers/claude/proxy/endpoint": "Existing health middleware uses endpoint.Manager. Retire when it accepts a provider-neutral contract.",
	}
	seen := make(map[string]bool)
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(name, ".go") {
			return nil
		}
		relative, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		source := filepath.ToSlash(relative)
		// Parse every OS/build-tag variant and test file without compiling it.
		set := token.NewFileSet()
		parsed, err := parser.ParseFile(set, name, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range parsed.Imports {
			value, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if !strings.HasPrefix(value, modulePrefix) {
				continue
			}
			target := strings.TrimPrefix(value, modulePrefix)
			key := source + " -> " + target
			if !forbiddenDependency(source, target) {
				continue
			}
			if _, allowed := exceptions[key]; allowed {
				seen[key] = true
				continue
			}
			t.Errorf("%s: forbidden dependency %s", set.Position(spec.Pos()), key)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for key, reason := range exceptions {
		if !seen[key] {
			t.Errorf("remove stale dependency exception %s (%s)", key, reason)
		}
	}
}

func TestForbiddenDependency(t *testing.T) {
	for _, tc := range []struct {
		source, target string
		want           bool
	}{
		{"internal/platform/new.go", "internal/app", true},
		{"internal/platform/new_windows.go", "internal/desktop/api", true},
		{"internal/platform/new_test.go", "internal/providers/claude/proxy", true},
		{"internal/platform/new.go", "internal/tracking", true},
		{"internal/platform/new.go", "internal/platform/events", false},
		{"internal/platform/new.go", "internal/buildinfo", false},
		{"internal/providers/claude/proxy/new.go", "internal/providers/codex/store", true},
		{"internal/providers/codex/proxy/new.go", "internal/providers/claude/store", true},
		{"internal/providers/codex/proxy/new.go", "internal/app", true},
		{"internal/providers/claude/proxy/new.go", "internal/desktop/api", true},
		{"internal/providers/claude/proxy/new.go", "internal/providers/claude/store", false},
		{"internal/providers/codex/proxy/new.go", "internal/providers/chatbridge", false},
		{"internal/app/new.go", "internal/providers/codex/store", false},
	} {
		t.Run(tc.source+"->"+tc.target, func(t *testing.T) {
			if got := forbiddenDependency(tc.source, tc.target); got != tc.want {
				t.Errorf("forbiddenDependency(%q, %q) = %v, want %v", tc.source, tc.target, got, tc.want)
			}
		})
	}
}

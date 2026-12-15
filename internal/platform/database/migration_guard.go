package database

import (
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	// Matches destructive DROP TABLE or DROP COLUMN statements in forward SQL migrations.
	destructiveDropPattern = regexp.MustCompile(`(?i)\bDROP\s+(TABLE|COLUMN)\b`)
	// Required confirmation marker proving two-phase Deprecate-before-Drop was followed:
	//   -- safe-drop: deprecated-in=00002 confirmed-unused-in-all-envs
	safeDropMarkerPattern = regexp.MustCompile(`(?m)^--\s*safe-drop:\s*deprecated-in=(\d+)\s+confirmed-unused-in-all-envs\s*$`)
	migrationVersionRegex = regexp.MustCompile(`^(\d+)_.*\.sql$`)
)

// ValidateMigrations enforces the Safe Schema Removal (Deprecate-before-Drop)
// policy across all *.sql migrations in fsys:
//
// Any `-- +goose Up` section containing `DROP TABLE` or `DROP COLUMN` is
// rejected unless it declares an explicit `-- safe-drop: deprecated-in=<ver>
// confirmed-unused-in-all-envs` header referencing an earlier migration version.
func ValidateMigrations(fsys fs.FS) error {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return fmt.Errorf("read migrations dir: %w", err)
	}

	versions := make(map[int64]string)
	var files []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		files = append(files, entry.Name())
		if m := migrationVersionRegex.FindStringSubmatch(entry.Name()); len(m) == 2 {
			if v, parseErr := strconv.ParseInt(m[1], 10, 64); parseErr == nil {
				versions[v] = entry.Name()
			}
		}
	}
	sort.Strings(files)

	for _, name := range files {
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", name, err)
		}

		upSQL := extractGooseUpSection(string(raw))
		upWithoutComments := stripSQLComments(upSQL)

		if !destructiveDropPattern.MatchString(upWithoutComments) {
			continue
		}

		match := safeDropMarkerPattern.FindStringSubmatch(upSQL)
		if len(match) != 2 {
			return fmt.Errorf(
				"migration %s contains DROP TABLE/COLUMN in -- +goose Up without safe-drop confirmation; "+
					"remove Go code and deprecate with COMMENT ON first, then drop in a later release with: "+
					"-- safe-drop: deprecated-in=<version> confirmed-unused-in-all-envs",
				name,
			)
		}

		deprecatedVersion, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil {
			return fmt.Errorf("migration %s has invalid deprecated-in version %q", name, match[1])
		}

		currMatch := migrationVersionRegex.FindStringSubmatch(name)
		if len(currMatch) != 2 {
			return fmt.Errorf("migration %s does not follow <version>_<name>.sql naming", name)
		}
		currVersion, _ := strconv.ParseInt(currMatch[1], 10, 64)

		if _, exists := versions[deprecatedVersion]; !exists || deprecatedVersion >= currVersion {
			return fmt.Errorf(
				"migration %s references deprecated-in=%d, which must be an existing earlier migration (< %d)",
				name, deprecatedVersion, currVersion,
			)
		}
	}
	return nil
}

func extractGooseUpSection(sql string) string {
	lines := strings.Split(sql, "\n")
	var out []string
	inUp := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "-- +goose Up"):
			inUp = true
			continue
		case strings.HasPrefix(trimmed, "-- +goose Down"):
			inUp = false
			continue
		}
		if inUp {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func stripSQLComments(sql string) string {
	lines := strings.Split(sql, "\n")
	var out []string
	for _, line := range lines {
		if idx := strings.Index(line, "--"); idx >= 0 {
			line = line[:idx]
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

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
	// Matches PostgreSQL's optional-COLUMN syntax in single- or multi-action ALTER TABLE statements:
	//   ALTER TABLE <tbl> DROP [IF EXISTS] <ident>
	//   ALTER TABLE <tbl> ADD COLUMN ..., DROP [IF EXISTS] <ident>
	alterTableStmtPattern     = regexp.MustCompile(`(?is)\bALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?(?:ONLY\s+)?[\w."]+[^;]*`)
	alterDropShorthandPattern = regexp.MustCompile(`(?i)(?:\bALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?(?:ONLY\s+)?[\w."]+\s+|,\s*)DROP\s+(?:IF\s+EXISTS\s+)?("?[\w.]+"?)`)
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

		if !hasDestructiveDrop(upWithoutComments) {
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

func hasDestructiveDrop(sql string) bool {
	if destructiveDropPattern.MatchString(sql) {
		return true
	}
	for _, stmt := range alterTableStmtPattern.FindAllString(sql, -1) {
		for _, m := range alterDropShorthandPattern.FindAllStringSubmatch(stmt, -1) {
			if len(m) < 2 {
				continue
			}
			kw := strings.ToUpper(strings.Trim(m[1], `"`))
			switch kw {
			case "CONSTRAINT", "DEFAULT", "NOT", "IDENTITY", "EXPRESSION":
				continue
			default:
				return true
			}
		}
	}
	return false
}

// stripSQLComments removes -- line comments and /* ... */ block comments in a
// single lexical pass while preserving single-quoted string literals so comment
// delimiters inside strings or line comments cannot mask subsequent SQL.
func stripSQLComments(sql string) string {
	var b strings.Builder
	b.Grow(len(sql))
	n := len(sql)
	for i := 0; i < n; {
		switch {
		case sql[i] == '\'':
			b.WriteByte(sql[i])
			i++
			for i < n {
				b.WriteByte(sql[i])
				if sql[i] == '\'' {
					i++
					if i < n && sql[i] == '\'' {
						b.WriteByte(sql[i])
						i++
						continue
					}
					break
				}
				i++
			}
		case sql[i] == '-' && i+1 < n && sql[i+1] == '-':
			i += 2
			for i < n && sql[i] != '\n' {
				i++
			}
		case sql[i] == '/' && i+1 < n && sql[i+1] == '*':
			b.WriteByte(' ')
			i += 2
			for i+1 < n && (sql[i] != '*' || sql[i+1] != '/') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				i = n
			}
		default:
			b.WriteByte(sql[i])
			i++
		}
	}
	return b.String()
}

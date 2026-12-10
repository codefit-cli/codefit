package scaffold_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/codefit-cli/codefit/internal/config"
	"github.com/codefit-cli/codefit/internal/scaffold"
)

// Previous behaviour under S8 (ADR 0101): .codefit.yaml became strict, and every
// config `codefit init` writes must still load. One project per shape init
// renders differently: a TypeScript Next/Prisma project (framework, ORM, schema
// path), a Go project, a TypeScript project whose schema is a proven SQL
// migration directory (database.type and schema_paths from discovery), and a
// stack no provider registers (the undetected sentinel, no path_criticality).
func TestGenerate_EveryShapeInitWritesLoadsUnderTheStrictFormat(t *testing.T) {
	cases := map[string]func(t *testing.T) string{
		"typescript next prisma": func(t *testing.T) string { return copyTree(t, sampleNext) },
		"go": func(t *testing.T) string {
			root := t.TempDir()
			writeFile(t, root, "go.mod", "module demo\n\ngo 1.25\n")
			return root
		},
		"typescript sql migrations": func(t *testing.T) string {
			root := t.TempDir()
			writeFile(t, root, "package.json", `{"name":"demo","dependencies":{"express":"4.0.0"}}`)
			mkdirs(t, root, "db/migrations")
			writeFile(t, root, "db/migrations/V1__init.sql", "CREATE TABLE users (id INT PRIMARY KEY);\n")
			return root
		},
		"undetected": func(t *testing.T) string {
			root := t.TempDir()
			writeFile(t, root, "pom.xml", "<project/>\n")
			return root
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			root := setup(t)
			res, err := scaffold.Generate(scaffold.Options{Root: root})
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			// The fixture is checked by what init made of it, not by its name.
			if name == "typescript sql migrations" && len(res.Info.SchemaPaths) == 0 {
				t.Fatalf("fixture did not produce a proven schema path: %+v", res.Info.SchemaCandidates)
			}
			path := filepath.Join(root, scaffold.ConfigName)
			if _, err := config.Load(path); err != nil {
				data, _ := os.ReadFile(path)
				t.Fatalf("the config init wrote does not load under the strict format: %v\n--- yaml ---\n%s", err, data)
			}
		})
	}
}

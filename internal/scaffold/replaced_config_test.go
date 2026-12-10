package scaffold_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/config"
	"github.com/codefit-cli/codefit/internal/scaffold"
)

// R7: when the config --force replaces cannot be loaded, Generate reports the
// load error instead of swallowing it, and still writes the new config.
func TestGenerate_ReportsAnUnloadableReplacedConfig(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module demo\n\ngo 1.25\n")
	writeFile(t, root, scaffold.ConfigName, "version: \"1\"\nproject:\n  name: demo\n  language: go\nignore:\n  paths: [\"vendor/**\"]\n")

	res, err := scaffold.Generate(scaffold.Options{Root: root, OverwriteConfig: true})
	if err != nil {
		t.Fatalf("Generate must still complete over an unloadable config: %v", err)
	}
	if res.ConfigAction != scaffold.ConfigOverwritten {
		t.Errorf("config action = %q, want overwritten", res.ConfigAction)
	}
	if res.ReplacedConfigError == nil {
		t.Fatal("Generate swallowed the load error of the config it replaced")
	}
	if !strings.Contains(res.ReplacedConfigError.Error(), "ignore has no effect in this version of codefit") {
		t.Errorf("the reported error is not the loader's: %v", res.ReplacedConfigError)
	}
	if _, err := config.Load(filepath.Join(root, scaffold.ConfigName)); err != nil {
		t.Errorf("the regenerated config does not load: %v", err)
	}
}

// Previous behaviour: a loadable replaced config, and a config that is not
// replaced at all, report no error.
func TestGenerate_NoReplacedConfigErrorWhenThereIsNone(t *testing.T) {
	for _, overwrite := range []bool{true, false} {
		root := t.TempDir()
		writeFile(t, root, "go.mod", "module demo\n\ngo 1.25\n")
		writeFile(t, root, scaffold.ConfigName, "version: \"1\"\nproject:\n  name: demo\n  language: go\n")
		res, err := scaffold.Generate(scaffold.Options{Root: root, OverwriteConfig: overwrite})
		if err != nil {
			t.Fatalf("Generate (overwrite=%v): %v", overwrite, err)
		}
		if res.ReplacedConfigError != nil {
			t.Errorf("overwrite=%v: Generate reports %v for a config that loads", overwrite, res.ReplacedConfigError)
		}
	}
}

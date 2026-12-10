package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/config"
)

// These tests lock R7 of S8 (false-all-clears, ADR 0101). `codefit init --force`
// loads the config it is about to replace, to report which database.schema_paths
// entries the new one drops. On main 3c78534 it swallowed a load error there and
// said nothing. Once .codefit.yaml became strict, a config that used to load can
// fail, and that silence would hide it: the regenerated file then drops the
// developer's settings without a word. init now says the old file could not be
// loaded and why, and still completes.

// unloadablePrevious is the sentence init prints when the config it replaced
// could not be loaded.
const unloadablePrevious = "The .codefit.yaml it replaced could not be loaded"

func TestInitForceSaysWhenTheReplacedConfigCannotBeLoaded(t *testing.T) {
	root := t.TempDir()
	writeTSProject(t, root)
	old := "version: \"1\"\nproject:\n  name: demo\n  language: typescript\n" +
		"knowledge: true\n" +
		"ignore:\n  paths: [\"src/**\"]\n"
	if err := os.WriteFile(filepath.Join(root, ".codefit.yaml"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := runInit(t, root, "", "--force")
	if err != nil {
		t.Fatalf("init --force must still complete over an unloadable config, got: %v\n%s", err, out)
	}
	for _, want := range []string{
		"(regenerated — commit this)",
		unloadablePrevious,
		`.codefit.yaml:5: unknown key "knowledge"`,
		".codefit.yaml:6: ignore has no effect in this version of codefit",
		"Anything the old file set that the new one does not carry is gone",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("init --force output does not say %q:\n%s", want, out)
		}
	}
	if _, err := config.Load(filepath.Join(root, ".codefit.yaml")); err != nil {
		t.Errorf("the regenerated config does not load: %v", err)
	}
}

// Previous behaviour: over a config that loads, init --force reports nothing
// about the old file, exactly as before.
func TestInitForceOverALoadableConfigSaysNothingAboutIt(t *testing.T) {
	root := t.TempDir()
	writeTSProject(t, root)
	old := "version: \"1\"\nproject:\n  name: demo\n  language: typescript\n"
	if err := os.WriteFile(filepath.Join(root, ".codefit.yaml"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runInit(t, root, "", "--force")
	if err != nil {
		t.Fatalf("init --force: %v\n%s", err, out)
	}
	if !strings.Contains(out, "(regenerated — commit this)") {
		t.Errorf("init --force did not regenerate:\n%s", out)
	}
	if strings.Contains(out, unloadablePrevious) {
		t.Errorf("init --force reports a loadable config as unloadable:\n%s", out)
	}
}

// Previous behaviour: without --force, a non-interactive init over an existing
// config leaves it alone and loads nothing, so it reports nothing about it
// either — even when that config no longer loads.
func TestInitWithoutForceLeavesAnUnloadableConfigAlone(t *testing.T) {
	root := t.TempDir()
	writeTSProject(t, root)
	old := "version: \"1\"\nproject:\n  name: demo\n  language: typescript\nignore: {}\n"
	if err := os.WriteFile(filepath.Join(root, ".codefit.yaml"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runInit(t, root, "", "--non-interactive")
	if err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	if !strings.Contains(out, "left unchanged") {
		t.Errorf("init without --force must leave the config unchanged:\n%s", out)
	}
	if strings.Contains(out, unloadablePrevious) {
		t.Errorf("init without --force reports on a config it did not replace:\n%s", out)
	}
	data, _ := os.ReadFile(filepath.Join(root, ".codefit.yaml"))
	if string(data) != old {
		t.Errorf("the config was modified without --force:\n%s", data)
	}
}

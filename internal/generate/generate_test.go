package generate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"

	"github.com/AreejAnjum/stackmigrate/internal/mapping"
)

func result() *mapping.Result {
	return &mapping.Result{
		Region:    "eu02",
		Resources: hclwrite.NewEmptyFile(),
		Variables: []mapping.Variable{
			{Name: "project_id", Type: "string", Description: "STACKIT project ID."},
			{Name: "allowed_cidrs", Type: "list(string)", Description: "Networks.", Default: hclwrite.TokensForTuple(nil)},
		},
	}
}

func TestFilesParseAndCarryRegion(t *testing.T) {
	files := Files(result())
	for name, src := range files {
		if _, diags := hclsyntax.ParseConfig(src, name, hcl.InitialPos); diags.HasErrors() {
			t.Fatalf("%s does not parse: %s\n%s", name, diags.Error(), src)
		}
	}
	versions := string(files["versions.tf"])
	if !strings.Contains(versions, `default_region = "eu02"`) || !strings.Contains(versions, ProviderVersion) {
		t.Fatalf("versions.tf:\n%s", versions)
	}
	vars := string(files["variables.tf"])
	if !strings.Contains(vars, "type        = list(string)") || !strings.Contains(vars, "default     = []") {
		t.Fatalf("variables.tf:\n%s", vars)
	}
	if strings.Count(vars, "default") != 1 {
		t.Fatal("project_id must stay required (no default)")
	}
}

func TestWriteRefusesToOverwrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	written, err := Write(dir, result())
	if err != nil || len(written) != 3 {
		t.Fatalf("first write: %v %v", written, err)
	}
	// Simulate a hand edit, then generate again.
	main := filepath.Join(dir, "main.tf")
	if err := os.WriteFile(main, []byte("# edited by hand\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(dir, result()); err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Fatalf("second write: %v", err)
	}
	b, _ := os.ReadFile(main)
	if string(b) != "# edited by hand\n" {
		t.Fatal("hand edit was lost")
	}
}

func TestBadTypeFallsBackToString(t *testing.T) {
	if got := string(typeTokens("list(").Bytes()); !strings.Contains(got, "string") {
		t.Fatalf("got %q", got)
	}
}

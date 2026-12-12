package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// go test ./cmd/stackmigrate -update rewrites the golden files after an
// intended change to the output. Review the diff before committing it.
var update = flag.Bool("update", false, "rewrite golden files")

const shopPlan = "../../testdata/shop-plan.json"

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("../../testdata/golden", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s changed; run go test ./cmd/stackmigrate -update and review the diff\n--- got ---\n%s", name, got)
	}
}

func runCLI(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(args, strings.NewReader(""), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestAssessText(t *testing.T) {
	code, out, errOut := runCLI(t, "assess", shopPlan)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	golden(t, "assess.txt", []byte(out))
}

func TestAssessJSON(t *testing.T) {
	code, out, _ := runCLI(t, "assess", "-format", "json", shopPlan)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	var doc struct {
		Readiness int            `json:"readiness"`
		Counts    map[string]int `json:"counts"`
		Findings  []struct {
			Address string `json:"address"`
			Status  string `json:"status"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, n := range doc.Counts {
		total += n
	}
	if total != len(doc.Findings) || len(doc.Findings) != 37 || doc.Readiness <= 0 {
		t.Fatalf("readiness %d, counts %v, findings %d", doc.Readiness, doc.Counts, len(doc.Findings))
	}
}

func TestMinReadinessExitCode(t *testing.T) {
	if code, _, _ := runCLI(t, "assess", "-min-readiness", "99", shopPlan); code != 2 {
		t.Fatalf("exit %d, want 2 below the threshold", code)
	}
	if code, _, _ := runCLI(t, "assess", "-min-readiness", "10", shopPlan); code != 0 {
		t.Fatalf("exit %d, want 0 above the threshold", code)
	}
}

func TestGenerate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "stackit")
	code, out, errOut := runCLI(t, "generate", "-out", dir, shopPlan)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "wrote "+filepath.Join(dir, "main.tf")) {
		t.Fatalf("output: %s", out)
	}
	for _, name := range []string{"versions.tf", "variables.tf", "main.tf", "MIGRATION.md"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		golden(t, name, b)
	}

	// A second run must not overwrite hand edits.
	if code, _, errOut := runCLI(t, "generate", "-out", dir, shopPlan); code != 1 || !strings.Contains(errOut, "refusing to overwrite") {
		t.Fatalf("second run: exit %d, %s", code, errOut)
	}
}

func TestBadInput(t *testing.T) {
	cases := [][]string{
		{},
		{"frobnicate"},
		{"assess"},
		{"assess", "missing.json"},
		{"assess", "-format", "yaml", shopPlan},
	}
	for _, args := range cases {
		if code, _, _ := runCLI(t, args...); code != 1 {
			t.Errorf("%v: exit %d, want 1", args, code)
		}
	}
}

func TestStdin(t *testing.T) {
	plan, err := os.ReadFile(shopPlan)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := run([]string{"assess", "-"}, bytes.NewReader(plan), &out, &bytes.Buffer{}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.HasPrefix(out.String(), "Readiness:") {
		t.Fatalf("output: %s", out.String())
	}
}

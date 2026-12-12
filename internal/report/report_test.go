package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/AreejAnjum/stackmigrate/internal/mapping"
)

func sample() *mapping.Result {
	return &mapping.Result{
		AWSRegion:  "eu-central-1",
		Region:     "eu01",
		RegionNote: "same country",
		Findings: []mapping.Finding{
			{Address: "aws_s3_bucket.a", Type: "aws_s3_bucket", Status: mapping.Direct, Target: "stackit_objectstorage_bucket.a"},
			{Address: "aws_vpc.main", Type: "aws_vpc", Status: mapping.Absorbed, Target: "project router"},
			{Address: "aws_db_instance.db", Type: "aws_db_instance", Status: mapping.Partial, Target: "stackit_postgresflex_instance.db",
				Notes: []string{"copy the data", "a | pipe"}},
			{Address: "aws_lambda_function.f", Type: "aws_lambda_function", Status: mapping.Manual, Target: "SKE", Notes: []string{"containerise it"}},
		},
	}
}

func TestText(t *testing.T) {
	var b bytes.Buffer
	if err := Text(&b, sample()); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"Readiness: 62%",
		"1 direct, 1 absorbed, 1 partial, 1 manual",
		"eu-central-1 -> STACKIT eu01",
		"Needs a decision (1):",
		"aws_lambda_function.f: containerise it",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	// Rows are ordered best first.
	if strings.Index(out, "aws_s3_bucket.a") > strings.Index(out, "aws_lambda_function.f") {
		t.Error("direct findings should come before manual ones")
	}
}

func TestMarkdownEscapesTableCells(t *testing.T) {
	var b bytes.Buffer
	if err := Markdown(&b, sample()); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.Contains(out, `a \| pipe`) {
		t.Errorf("pipe in a note must be escaped or it breaks the table:\n%s", out)
	}
	if !strings.Contains(out, "copy the data<br>a") {
		t.Error("notes should be joined with line breaks inside one cell")
	}
	for _, section := range []string{"## Generated, ready to apply (1)", "## Not needed on STACKIT (1)", "## Generated, needs follow-up (1)", "## Needs a decision (1)"} {
		if !strings.Contains(out, section) {
			t.Errorf("missing section %q", section)
		}
	}
}

func TestJSON(t *testing.T) {
	var b bytes.Buffer
	if err := JSON(&b, sample()); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		AWSRegion string            `json:"aws_region"`
		Readiness int               `json:"readiness"`
		Counts    map[string]int    `json:"counts"`
		Findings  []mapping.Finding `json:"findings"`
	}
	if err := json.Unmarshal(b.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.AWSRegion != "eu-central-1" || doc.Readiness != 62 || doc.Counts["manual"] != 1 || len(doc.Findings) != 4 {
		t.Fatalf("doc = %+v", doc)
	}
}

func TestUnknownRegion(t *testing.T) {
	r := sample()
	r.AWSRegion = ""
	var b bytes.Buffer
	_ = Text(&b, r)
	if !strings.Contains(b.String(), "unknown -> STACKIT") {
		t.Fatalf("got %s", b.String())
	}
}

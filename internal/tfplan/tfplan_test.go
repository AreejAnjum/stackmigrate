package tfplan

import (
	"strings"
	"testing"
)

const planDoc = `{
  "format_version": "1.2",
  "planned_values": {
    "root_module": {
      "resources": [
        {"address": "aws_security_group.web", "mode": "managed", "type": "aws_security_group", "name": "web",
         "values": {"name": "web", "ingress": [{"from_port": 443, "to_port": 443, "protocol": "tcp", "cidr_blocks": ["0.0.0.0/0"]}]}},
        {"address": "aws_instance.app[0]", "mode": "managed", "type": "aws_instance", "name": "app", "index": 0,
         "values": {"instance_type": "t3.medium", "monitoring": true}},
        {"address": "data.aws_ami.ubuntu", "mode": "data", "type": "aws_ami", "name": "ubuntu", "values": {}}
      ],
      "child_modules": [
        {"address": "module.db", "resources": [
          {"address": "module.db.aws_security_group_rule.from_web", "mode": "managed", "type": "aws_security_group_rule", "name": "from_web",
           "values": {"type": "ingress", "from_port": 5432, "to_port": 5432, "protocol": "tcp"}}
        ]}
      ]
    }
  },
  "configuration": {
    "provider_config": {"aws": {"name": "aws", "expressions": {"region": {"constant_value": "eu-central-1"}}}},
    "root_module": {
      "resources": [{"address": "aws_instance.app", "expressions": {"vpc_security_group_ids": {"references": ["aws_security_group.web.id", "aws_security_group.web"]}}}],
      "module_calls": {"db": {"module": {"resources": [
        {"address": "aws_security_group_rule.from_web", "expressions": {
          "security_group_id": {"references": ["aws_security_group.db.id", "aws_security_group.db"]},
          "source_security_group_id": {"references": ["var.web_sg_id"]}}}
      ]}}}
    }
  }
}`

func TestReadPlan(t *testing.T) {
	p, err := Read(strings.NewReader(planDoc))
	if err != nil {
		t.Fatal(err)
	}
	if p.Region != "eu-central-1" {
		t.Fatalf("region = %q", p.Region)
	}
	if len(p.Resources) != 3 {
		t.Fatalf("want 3 managed resources (data sources skipped), got %d", len(p.Resources))
	}
	// Sorted by address.
	app, sg, rule := p.Resources[0], p.Resources[1], p.Resources[2]
	if app.Address != "aws_instance.app[0]" || sg.Type != "aws_security_group" || rule.Module() != "module.db" {
		t.Fatalf("unexpected order or fields: %+v", p.Resources)
	}
	if app.Key() != "aws_instance.app[0]" || app.String("instance_type") != "t3.medium" || !app.Bool("monitoring") {
		t.Fatalf("app = %+v", app)
	}
	if got := app.References("vpc_security_group_ids"); len(got) != 1 || got[0] != "aws_security_group.web" {
		t.Fatalf("app refs = %v", got)
	}
	// References inside a module are relative to that module; variables are dropped.
	if got := rule.References("security_group_id"); len(got) != 1 || got[0] != "aws_security_group.db" {
		t.Fatalf("rule refs = %v", got)
	}
	if got := rule.References("source_security_group_id"); len(got) != 0 {
		t.Fatalf("variable reference should be ignored, got %v", got)
	}
	ingress := sg.List("ingress")
	if len(ingress) != 1 || ingress[0]["protocol"] != "tcp" {
		t.Fatalf("ingress = %v", ingress)
	}
}

func TestReadState(t *testing.T) {
	doc := `{"format_version":"1.0","values":{"root_module":{"resources":[
		{"address":"aws_s3_bucket.logs","mode":"managed","type":"aws_s3_bucket","name":"logs","values":{"bucket":"acme-logs"}}]}}}`
	p, err := Read(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Resources) != 1 || p.Resources[0].String("bucket") != "acme-logs" {
		t.Fatalf("resources = %+v", p.Resources)
	}
}

func TestReadErrors(t *testing.T) {
	for name, doc := range map[string]string{
		"not json":          `resource "aws_s3_bucket" "x" {}`,
		"no format version": `{"planned_values":{}}`,
		"empty plan":        `{"format_version":"1.2"}`,
	} {
		if _, err := Read(strings.NewReader(doc)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestKeyWithForEach(t *testing.T) {
	r := Resource{Type: "aws_s3_bucket", Name: "b", Index: "logs"}
	if r.Key() != "aws_s3_bucket.b[logs]" {
		t.Fatalf("key = %s", r.Key())
	}
}

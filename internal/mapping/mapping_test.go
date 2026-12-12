package mapping

import (
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/AreejAnjum/stackmigrate/internal/tfplan"
)

// planFrom builds a plan from resources in the root module, with optional
// configuration references given as address -> attribute -> targets.
func planFrom(t *testing.T, region string, resources string, refs string) *tfplan.Plan {
	t.Helper()
	if refs == "" {
		refs = "[]"
	}
	doc := `{"format_version":"1.2","planned_values":{"root_module":{"resources":` + resources + `}},
		"configuration":{"provider_config":{"aws":{"name":"aws","expressions":{"region":{"constant_value":"` + region + `"}}}},
		"root_module":{"resources":` + refs + `}}}`
	p, err := tfplan.Read(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func generated(t *testing.T, res *Result) string {
	t.Helper()
	src := res.Resources.Bytes()
	if _, diags := hclsyntax.ParseConfig(src, "main.tf", hcl.InitialPos); diags.HasErrors() {
		t.Fatalf("generated HCL does not parse: %s\n%s", diags.Error(), src)
	}
	// Collapse alignment spaces so assertions do not depend on formatting.
	return spaces.ReplaceAllString(string(src), " ")
}

var spaces = regexp.MustCompile(` {2,}`)

func finding(t *testing.T, res *Result, addr string) Finding {
	t.Helper()
	for _, f := range res.Findings {
		if f.Address == addr {
			return f
		}
	}
	t.Fatalf("no finding for %s", addr)
	return Finding{}
}

func TestSecurityGroupRules(t *testing.T) {
	p := planFrom(t, "eu-central-1", `[
		{"address":"aws_security_group.web","mode":"managed","type":"aws_security_group","name":"web","values":{"name":"web",
		 "ingress":[
			{"protocol":"6","from_port":80,"to_port":80,"cidr_blocks":["10.0.0.0/8","192.168.0.0/16"]},
			{"protocol":"icmp","from_port":8,"to_port":0,"cidr_blocks":["0.0.0.0/0"]},
			{"protocol":"-1","from_port":0,"to_port":0,"self":true},
			{"protocol":"tcp","from_port":0,"to_port":65535,"cidr_blocks":["10.1.0.0/16"],"security_groups":["sg-123"]}],
		 "egress":[{"protocol":"-1","from_port":0,"to_port":0,"cidr_blocks":["0.0.0.0/0"]}]}}]`, "")
	res := Map(p)
	src := generated(t, res)

	for _, want := range []string{
		`ip_range = "10.0.0.0/8"`,
		`ip_range = "192.168.0.0/16"`,
		`name = "tcp"`, // protocol number 6 became a name
		`name = "icmp"`,
		"type = 8",
		"remote_security_group_id = stackit_security_group.web.security_group_id", // self
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in\n%s", want, src)
		}
	}
	if strings.Count(src, `resource "stackit_security_group_rule"`) != 5 {
		t.Errorf("want 5 rules (2 CIDRs, icmp, self, all ports), got:\n%s", src)
	}
	if strings.Contains(src, "max = 65535") {
		t.Error("an all-ports rule should not get a port range")
	}
	f := finding(t, res, "aws_security_group.web")
	notes := strings.Join(f.Notes, " ")
	if !strings.Contains(notes, "egress rule was not copied") || !strings.Contains(notes, "other security groups by ID") {
		t.Errorf("notes = %v", f.Notes)
	}
}

func TestStandaloneRuleNeedsItsGroup(t *testing.T) {
	p := planFrom(t, "eu-central-1", `[
		{"address":"aws_security_group_rule.orphan","mode":"managed","type":"aws_security_group_rule","name":"orphan",
		 "values":{"type":"ingress","protocol":"tcp","from_port":22,"to_port":22,"cidr_blocks":["10.0.0.0/8"]}}]`,
		`[{"address":"aws_security_group_rule.orphan","expressions":{"security_group_id":{"references":["var.sg_id"]}}}]`)
	res := Map(p)
	if f := finding(t, res, "aws_security_group_rule.orphan"); f.Status != Manual {
		t.Fatalf("status = %s", f.Status)
	}
	if strings.Contains(generated(t, res), "stackit_security_group_rule") {
		t.Fatal("a rule without its group must not be generated")
	}
}

func TestDatabaseEngines(t *testing.T) {
	p := planFrom(t, "eu-west-1", `[
		{"address":"aws_db_instance.pg","mode":"managed","type":"aws_db_instance","name":"pg","values":{"engine":"postgres","engine_version":"15.7","instance_class":"db.r6g.xlarge","allocated_storage":250,"multi_az":false,"backup_window":"23:05-23:35"}},
		{"address":"aws_db_instance.mssql","mode":"managed","type":"aws_db_instance","name":"mssql","values":{"engine":"sqlserver-se","instance_class":"db.m5.xlarge"}},
		{"address":"aws_db_instance.ora","mode":"managed","type":"aws_db_instance","name":"ora","values":{"engine":"oracle-ee","instance_class":"db.m5.large"}},
		{"address":"aws_rds_cluster.aurora","mode":"managed","type":"aws_rds_cluster","name":"aurora","values":{"engine":"aurora-postgresql","engine_version":"16.2"}}]`, "")
	res := Map(p)
	src := generated(t, res)
	for _, want := range []string{
		`flavor_id = "4.32-single"`, // r6g.xlarge: 4 vCPU, 32 GB, single AZ
		`version = "15"`,
		"size = 250",
		`backup_schedule = "5 23 * * *"`,
		`resource "stackit_sqlserverflex_instance" "mssql"`,
		`flavor_id = "2.16-replica"`, // Aurora defaults to db.r6g.large and is always replicated
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in\n%s", want, src)
		}
	}
	if f := finding(t, res, "aws_db_instance.ora"); f.Status != Manual {
		t.Errorf("oracle status = %s", f.Status)
	}
	if !strings.Contains(strings.Join(finding(t, res, "aws_rds_cluster.aurora").Notes, " "), "Aurora specific") {
		t.Error("aurora note missing")
	}
	if res.Region != "eu01" || !strings.Contains(res.RegionNote, "EU") {
		t.Errorf("region %s note %q", res.Region, res.RegionNote)
	}
}

func TestMemcachedIsManual(t *testing.T) {
	p := planFrom(t, "eu-central-1", `[{"address":"aws_elasticache_cluster.c","mode":"managed","type":"aws_elasticache_cluster","name":"c","values":{"engine":"memcached"}}]`, "")
	if f := finding(t, Map(p), "aws_elasticache_cluster.c"); f.Status != Manual {
		t.Fatalf("status = %s", f.Status)
	}
}

func TestSharedInstances(t *testing.T) {
	p := planFrom(t, "eu-central-1", `[
		{"address":"aws_sqs_queue.a","mode":"managed","type":"aws_sqs_queue","name":"a","values":{"name":"a","fifo_queue":true}},
		{"address":"aws_sqs_queue.b","mode":"managed","type":"aws_sqs_queue","name":"b","values":{"name":"b"}},
		{"address":"aws_secretsmanager_secret.x","mode":"managed","type":"aws_secretsmanager_secret","name":"x","values":{}},
		{"address":"aws_secretsmanager_secret.y","mode":"managed","type":"aws_secretsmanager_secret","name":"y","values":{}}]`, "")
	res := Map(p)
	src := generated(t, res)
	if strings.Count(src, `resource "stackit_rabbitmq_instance"`) != 1 || strings.Count(src, `resource "stackit_secretsmanager_instance"`) != 1 {
		t.Fatalf("queues and secrets should share one instance each:\n%s", src)
	}
	if !strings.Contains(strings.Join(finding(t, res, "aws_sqs_queue.a").Notes, " "), "FIFO") {
		t.Error("FIFO note missing")
	}
}

func TestUnknownAndNonAWS(t *testing.T) {
	p := planFrom(t, "", `[
		{"address":"aws_glue_job.etl","mode":"managed","type":"aws_glue_job","name":"etl","values":{}},
		{"address":"tls_private_key.k","mode":"managed","type":"tls_private_key","name":"k","values":{}},
		{"address":"aws_iam_policy.p","mode":"managed","type":"aws_iam_policy","name":"p","values":{}}]`, "")
	res := Map(p)
	if f := finding(t, res, "aws_glue_job.etl"); f.Status != Manual || f.Target != "unknown" {
		t.Errorf("glue = %+v", f)
	}
	if f := finding(t, res, "tls_private_key.k"); f.Status != Absorbed {
		t.Errorf("tls = %+v", f)
	}
	if f := finding(t, res, "aws_iam_policy.p"); f.Status != Manual || !strings.Contains(f.Target, "service accounts") {
		t.Errorf("iam = %+v", f)
	}
	if !strings.Contains(res.RegionNote, "not set") {
		t.Errorf("region note %q", res.RegionNote)
	}
}

func TestLabelsAreUniqueAndValid(t *testing.T) {
	c := &ctx{labels: map[string]bool{}}
	a := c.unique("stackit_network", "app")
	b := c.unique("stackit_network", "app")
	d := c.unique("stackit_network", "9-lives!")
	if a != "app" || b != "app_2" || d != "r_9_lives" {
		t.Fatalf("labels %q %q %q", a, b, d)
	}
}

func TestSkeName(t *testing.T) {
	for in, want := range map[string]string{
		"shop-production-eks": "shop-prod",
		"Payments_Cluster":    "paymentsclu",
		"9lives":              "k9lives",
		"a-very-long-name-":   "a-very-long",
	} {
		if got := skeName(in); got != want {
			t.Errorf("skeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBackupCron(t *testing.T) {
	for in, want := range map[string]string{
		"03:00-04:00": "0 3 * * *",
		"00:30-01:00": "30 0 * * *",
		"":            "0 2 * * *",
		"garbage":     "0 2 * * *",
	} {
		if got := backupCron(in); got != want {
			t.Errorf("backupCron(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestScore(t *testing.T) {
	r := &Result{Findings: []Finding{{Status: Direct}, {Status: Absorbed}, {Status: Partial}, {Status: Manual}}}
	if r.Score() != 62 { // (1 + 1 + 0.5) / 4
		t.Fatalf("score = %d", r.Score())
	}
	if (&Result{}).Score() != 100 {
		t.Fatal("an empty plan has nothing to migrate")
	}
}

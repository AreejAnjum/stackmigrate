package mapping

import (
	"fmt"
	"strings"

	"github.com/hashicorp/hcl/v2/hclwrite"

	"github.com/AreejAnjum/stackmigrate/internal/catalog"
	"github.com/AreejAnjum/stackmigrate/internal/tfplan"
)

// backupCron turns an RDS backup window like "03:00-04:00" into a daily cron
// expression at the start of the window.
func backupCron(window string) string {
	start, _, _ := strings.Cut(window, "-")
	hour, minute, ok := strings.Cut(start, ":")
	if !ok || len(hour) != 2 || len(minute) != 2 {
		return "0 2 * * *"
	}
	return fmt.Sprintf("%s %s * * *", strings.TrimLeft(minute, "0")+zeroIfEmpty(minute), strings.TrimLeft(hour, "0")+zeroIfEmpty(hour))
}

func zeroIfEmpty(s string) string {
	if strings.TrimLeft(s, "0") == "" {
		return "0"
	}
	return ""
}

func majorVersion(v, fallback string) string {
	if v == "" {
		return fallback
	}
	major, _, _ := strings.Cut(v, ".")
	return major
}

func (c *ctx) allowedCIDRs() {
	c.variable(Variable{
		Name:        "allowed_cidrs",
		Type:        "list(string)",
		Description: "Networks allowed to reach the databases, for example the SKE cluster's egress ranges.",
		Default:     strList(nil),
	})
}

func databaseRule(c *ctx, r tfplan.Resource) Finding {
	engine := r.String("engine")
	class := r.String("instance_class")
	storage := r.Number("allocated_storage")
	if storage == 0 {
		storage = 20
	}
	multiAZ := r.Bool("multi_az")
	if r.Type == "aws_rds_cluster" {
		multiAZ = true // Aurora replicates across zones by design
		if s := r.String("db_cluster_instance_class"); s != "" {
			class = s
		}
		if class == "" {
			class = "db.r6g.large"
		}
	}
	size, sizeErr := catalog.ParseAWS(class)
	if sizeErr != nil {
		size = catalog.Size{VCPU: 2, RAMGB: 8}
	}
	label := ""
	notes := []string{}
	if sizeErr != nil {
		notes = append(notes, sizeErr.Error()+", sized as 2 vCPU / 8 GB")
	}

	switch {
	case strings.Contains(engine, "postgres"):
		label = c.label("stackit_postgresflex_instance", r)
		flavor := catalog.FlexFlavor(size)
		if multiAZ {
			flavor += "-replica"
		} else {
			flavor += "-single"
		}
		c.allowedCIDRs()
		todos := []string{"check that flavor " + flavor + " exists: stackit postgresflex options --flavors"}
		attrs := []attr{
			a("name", str(name(r, "identifier", label))),
			a("version", str(majorVersion(r.String("engine_version"), "17"))),
			a("flavor_id", str(flavor)),
			a("storage", obj(a("class", str("premium-perf2-stackit")), a("size", num(storage)))),
			a("backup_schedule", str(backupCron(r.String("backup_window")))),
			a("network", obj(a("acl", ref("var.allowed_cidrs")))),
		}
		c.resource("stackit_postgresflex_instance", label, r.Address, todos, attrs...)
		notes = append(notes,
			fmt.Sprintf("%s -> PostgreSQL Flex %s", class, flavor),
			"copy the data with pg_dump and pg_restore, or with logical replication for little downtime",
			"check the extensions you use against the ones PostgreSQL Flex offers")
		if r.Type == "aws_rds_cluster" {
			notes = append(notes, "Aurora specific features (global databases, backtrack, serverless scaling) have no equivalent")
		}
		c.remember(r, "stackit_postgresflex_instance", label)
		return Finding{Status: Partial, Target: "stackit_postgresflex_instance." + label, Notes: append(notes, todos...)}

	case strings.Contains(engine, "mysql") || strings.Contains(engine, "mariadb"):
		label = c.label("stackit_mariadb_instance", r)
		plan := "stackit-mariadb-1.2.10-single"
		if multiAZ {
			plan = "stackit-mariadb-1.2.10-replica"
		}
		c.allowedCIDRs()
		todos := []string{"plan " + plan + " is the smallest; pick the plan that matches " + class + ": stackit mariadb plans"}
		c.resource("stackit_mariadb_instance", label, r.Address, todos,
			a("name", str(name(r, "identifier", label))),
			a("version", str("10.11")),
			a("plan_name", str(plan)),
			a("parameters", obj(a("sgw_acl", hclJoin("var.allowed_cidrs")))))
		if strings.Contains(engine, "mysql") {
			notes = append(notes, "STACKIT offers MariaDB, not MySQL: test the application against MariaDB 10.11 (JSON functions, roles and some MySQL 8 syntax differ)")
		}
		notes = append(notes, "copy the data with mysqldump or mariadb-dump")
		c.remember(r, "stackit_mariadb_instance", label)
		return Finding{Status: Partial, Target: "stackit_mariadb_instance." + label, Notes: append(notes, todos...)}

	case strings.HasPrefix(engine, "sqlserver"):
		label = c.label("stackit_sqlserverflex_instance", r)
		flavor := catalog.FlexFlavor(size)
		todos := []string{"check that flavor " + flavor + " exists: stackit sqlserverflex options --flavors"}
		c.resource("stackit_sqlserverflex_instance", label, r.Address, todos,
			a("name", str(name(r, "identifier", label))),
			a("version", str("2022")),
			a("flavor_id", str(flavor)),
			a("storage", obj(a("class", str("premium-perf2-stackit")), a("size", num(storage)))),
			a("backup_schedule", str(backupCron(r.String("backup_window")))))
		notes = append(notes, "restore a native backup (.bak) into SQL Server Flex; editions other than Standard may need a licence check")
		c.remember(r, "stackit_sqlserverflex_instance", label)
		return Finding{Status: Partial, Target: "stackit_sqlserverflex_instance." + label, Notes: append(notes, todos...)}
	}
	return Finding{Status: Manual, Target: "self managed on stackit_server or SKE", Notes: []string{
		"no managed STACKIT service for engine " + engine + "; run it on a server or in Kubernetes, or move to PostgreSQL"}}
}

// hclJoin renders join(",", var.x) for attributes that expect a comma
// separated string.
func hclJoin(v string) hclwrite.Tokens {
	return hclwrite.TokensForFunctionCall("join", str(","), ref(v))
}

func cacheRule(c *ctx, r tfplan.Resource) Finding {
	engine := r.String("engine")
	if engine == "" {
		engine = "redis" // replication groups default to Redis
	}
	if engine == "memcached" {
		return Finding{Status: Manual, Target: "stackit_valkey_instance", Notes: []string{
			"STACKIT has no Memcached; Valkey covers the same caching use but the client library changes"}}
	}
	label := c.label("stackit_valkey_instance", r)
	plan := "stackit-keyvalue-1.2.10-single"
	if r.Type == "aws_elasticache_replication_group" || r.Number("num_cache_nodes") > 1 {
		plan = "stackit-keyvalue-1.2.10-replica"
	}
	c.allowedCIDRs()
	todos := []string{"pick the plan and version for " + r.String("node_type") + ": stackit valkey plans"}
	c.resource("stackit_valkey_instance", label, r.Address, todos,
		a("name", str(name(r, "cluster_id", label))),
		a("version", str("8")),
		a("plan_name", str(plan)),
		a("parameters", obj(a("sgw_acl", hclJoin("var.allowed_cidrs")))))
	notes := []string{"Valkey speaks the Redis protocol: clients keep working, only the endpoint and credentials change",
		"cache contents are not migrated; a cold cache refills on its own"}
	c.remember(r, "stackit_valkey_instance", label)
	return Finding{Status: Partial, Target: "stackit_valkey_instance." + label, Notes: append(notes, todos...)}
}

func bucketRule(c *ctx, r tfplan.Resource) Finding {
	bucket := r.String("bucket")
	label := c.label("stackit_objectstorage_bucket", r)
	if bucket == "" {
		bucket = strings.ReplaceAll(label, "_", "-")
	}
	c.resource("stackit_objectstorage_bucket", label, r.Address, nil, a("name", str(bucket)))
	c.remember(r, "stackit_objectstorage_bucket", label)
	return Finding{Status: Direct, Target: "stackit_objectstorage_bucket." + label, Notes: []string{
		"STACKIT Object Storage speaks the S3 API: copy objects with rclone or aws s3 sync against the STACKIT endpoint",
		"access works with stackit_objectstorage_credentials_group keys instead of IAM policies"}}
}

func bucketSettingRule(_ *ctx, r tfplan.Resource) Finding {
	setting := strings.TrimPrefix(r.Type, "aws_s3_bucket_")
	return Finding{Status: Manual, Target: "S3 API on STACKIT", Notes: []string{
		"bucket " + strings.ReplaceAll(setting, "_", " ") + " is not part of the STACKIT provider; set it through the S3 API against the STACKIT endpoint if it is supported there"}}
}

// sharedInstance creates one instance of a service the first time it is
// needed and returns its label. Several SQS queues share one RabbitMQ.
func (c *ctx) sharedInstance(typ, label, source string, attrs ...attr) (string, bool) {
	if l, ok := c.singleton[typ]; ok {
		return l, false
	}
	l := c.unique(typ, label)
	c.resource(typ, l, source, nil, attrs...)
	c.singleton[typ] = l
	return l, true
}

func secretRule(c *ctx, r tfplan.Resource) Finding {
	l, _ := c.sharedInstance("stackit_secretsmanager_instance", "secrets", r.Address+" (one instance for all secrets)",
		a("name", str("secrets")))
	return Finding{Status: Partial, Target: "stackit_secretsmanager_instance." + l, Notes: []string{
		"STACKIT Secrets Manager is Vault compatible: write the values with vault kv put, the plan never contains them",
		"applications switch from the AWS SDK to a Vault client or the External Secrets Operator"}}
}

func queueRule(c *ctx, r tfplan.Resource) Finding {
	c.allowedCIDRs()
	l, _ := c.sharedInstance("stackit_rabbitmq_instance", "messaging", r.Address+" (one broker for all queues)",
		a("name", str("messaging")),
		a("version", str("4.1")),
		a("plan_name", str("stackit-rabbitmq-1.2.10-replica")),
		a("parameters", obj(a("sgw_acl", hclJoin("var.allowed_cidrs")))))
	notes := []string{"queue " + name(r, "name", r.Name) + " is declared by the application over AMQP, not in Terraform",
		"code changes from the SQS API to an AMQP client; visibility timeout becomes ack plus redelivery"}
	if r.Bool("fifo_queue") {
		notes = append(notes, "FIFO: use a single active consumer or a quorum queue to keep the order")
	}
	return Finding{Status: Partial, Target: "stackit_rabbitmq_instance." + l, Notes: notes}
}

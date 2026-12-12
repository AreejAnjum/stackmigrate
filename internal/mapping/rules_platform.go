package mapping

import (
	"fmt"
	"strings"

	"github.com/hashicorp/hcl/v2/hclwrite"

	"github.com/AreejAnjum/stackmigrate/internal/catalog"
	"github.com/AreejAnjum/stackmigrate/internal/tfplan"
)

// skeName shortens a cluster name to what SKE accepts: 11 characters,
// lowercase letters, digits and dashes, starting with a letter.
func skeName(n string) string {
	n = strings.ToLower(n)
	for long, short := range map[string]string{"production": "prod", "staging": "stg", "development": "dev"} {
		n = strings.ReplaceAll(n, long, short)
	}
	for _, suffix := range []string{"-eks", "-cluster", "-k8s"} {
		n = strings.TrimSuffix(n, suffix)
	}
	var b strings.Builder
	for _, r := range n {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" || out[0] < 'a' || out[0] > 'z' {
		out = "k" + out
	}
	if len(out) > 11 {
		out = strings.TrimRight(out[:11], "-")
	}
	return out
}

func clusterRule(c *ctx, r tfplan.Resource) Finding {
	label := c.label("stackit_ske_cluster", r)
	awsName := name(r, "name", label)
	clusterName := skeName(awsName)
	zones := []string{c.region + "-1", c.region + "-2", c.region + "-3"}

	var pools []hclwrite.Tokens
	var notes []string
	if clusterName != awsName {
		notes = append(notes, fmt.Sprintf("SKE cluster names are at most 11 characters: %q becomes %q", awsName, clusterName))
	}
	for _, ng := range c.plan.Resources {
		if ng.Type != "aws_eks_node_group" || ng.Module() != r.Module() {
			continue
		}
		belongs := ng.String("cluster_name") == awsName
		for _, rf := range ng.References("cluster_name") {
			if rf == r.Type+"."+r.Name {
				belongs = true
			}
		}
		if !belongs {
			continue
		}
		types := ng.Strings("instance_types")
		if len(types) == 0 {
			types = []string{"t3.medium"} // the EKS default
		}
		size, err := catalog.ParseAWS(types[0])
		if err != nil {
			notes = append(notes, fmt.Sprintf("node group %s: %v, using g3i.4", ng.Name, err))
			size = catalog.Size{VCPU: 4, RAMGB: 16}
		}
		mt, _ := catalog.Closest(size)
		minimum, maximum := 1.0, 3.0
		if sc := ng.List("scaling_config"); len(sc) > 0 {
			minimum, maximum = toFloat(sc[0]["min_size"]), toFloat(sc[0]["max_size"])
		}
		if minimum < 1 {
			notes = append(notes, fmt.Sprintf("node group %s scales to zero on AWS; the SKE pool keeps at least one node", ng.Name))
			minimum = 1
		}
		if maximum < minimum {
			maximum = minimum
		}
		// Spread across as many zones as the minimum allows: one node per zone.
		poolZones := zones
		if int(minimum) < len(zones) {
			poolZones = zones[:int(minimum)]
		}
		pools = append(pools, obj(
			a("name", str(skeName(ng.Name))),
			a("machine_type", str(mt.Name)),
			a("os_name", str("flatcar")),
			a("minimum", num(minimum)),
			a("maximum", num(maximum)),
			a("availability_zones", strList(poolZones)),
			// Updates add one node per zone at a time and never remove one first.
			a("max_surge", num(float64(len(poolZones)))),
			a("max_unavailable", num(0)),
		))
		notes = append(notes, fmt.Sprintf("node group %s: %s -> %s, %g to %g nodes", ng.Name, types[0], mt.Name, minimum, maximum))
	}
	var todos []string
	if len(pools) == 0 {
		todos = append(todos, "no node groups found for this cluster, size the default pool")
		pools = append(pools, obj(
			a("name", str("default")),
			a("machine_type", str("g3i.4")),
			a("os_name", str("flatcar")),
			a("minimum", num(2)),
			a("maximum", num(4)),
			a("availability_zones", strList(zones[:2])),
			a("max_surge", num(2)),
			a("max_unavailable", num(0)),
		))
	}
	c.resource("stackit_ske_cluster", label, r.Address, todos,
		a("name", str(clusterName)),
		a("node_pools", hclwrite.TokensForTuple(pools)),
		a("maintenance", obj(
			a("enable_kubernetes_version_updates", boolean(true)),
			a("enable_machine_image_version_updates", boolean(true)),
			a("start", str("01:00:00Z")),
			a("end", str("03:00:00Z")),
		)))
	c.remember(r, "stackit_ske_cluster", label)
	notes = append(notes,
		"SKE picks a supported Kubernetes version and keeps it updated in the maintenance window",
		"workloads move with their manifests; replace EBS storage classes, the AWS load balancer controller and IAM roles for service accounts")
	return Finding{Status: Partial, Target: "stackit_ske_cluster." + label, Notes: append(notes, todos...)}
}

func zoneRule(c *ctx, r tfplan.Resource) Finding {
	label := c.label("stackit_dns_zone", r)
	dnsName := strings.TrimSuffix(r.String("name"), ".")
	attrs := []attr{a("name", str(dnsName)), a("dns_name", str(dnsName))}
	notes := []string{"after the records are in place, change the NS records at the registrar to the STACKIT name servers"}
	if len(r.List("vpc")) > 0 {
		notes = append(notes, "this is a private zone in AWS; STACKIT DNS zones are public unless restricted with acl")
	}
	c.resource("stackit_dns_zone", label, r.Address, nil, attrs...)
	c.remember(r, "stackit_dns_zone", label)
	return Finding{Status: Direct, Target: "stackit_dns_zone." + label, Notes: notes}
}

func recordRule(c *ctx, r tfplan.Resource) Finding {
	if len(r.List("alias")) > 0 {
		return Finding{Status: Manual, Target: "stackit_dns_record_set", Notes: []string{
			"alias records are AWS specific: point an A record at the STACKIT load balancer IP, or a CNAME at its host name"}}
	}
	zones := c.lookup(r, "zone_id")
	if len(zones) == 0 {
		return Finding{Status: Manual, Target: "stackit_dns_record_set", Notes: []string{"the hosted zone is not in this plan, create the record in its STACKIT zone by hand"}}
	}
	records := r.Strings("records")
	if len(records) == 0 {
		return Finding{Status: Manual, Target: "stackit_dns_record_set", Notes: []string{"record values are only known after apply (they point at other resources), fill them in by hand"}}
	}
	label := c.label("stackit_dns_record_set", r)
	attrs := []attr{
		a("zone_id", ref(zones[0]+".zone_id")),
		a("name", str(strings.TrimSuffix(r.String("name"), "."))),
		a("type", str(r.String("type"))),
		a("records", strList(records)),
	}
	if ttl := r.Number("ttl"); ttl > 0 {
		attrs = append(attrs, a("ttl", num(ttl)))
	}
	c.resource("stackit_dns_record_set", label, r.Address, nil, attrs...)
	notes := []string{}
	if r.String("set_identifier") != "" {
		notes = append(notes, "routing policies (weighted, latency, failover) are not carried over, this is a plain record")
	}
	return Finding{Status: Direct, Target: "stackit_dns_record_set." + label, Notes: notes}
}

func loadBalancerRule(_ *ctx, r tfplan.Resource) Finding {
	if r.String("load_balancer_type") == "network" {
		return Finding{Status: Manual, Target: "stackit_loadbalancer", Notes: []string{
			"layer 4 load balancer: create stackit_loadbalancer with listeners and target pools from the old target groups"}}
	}
	return Finding{Status: Manual, Target: "stackit_application_load_balancer or an ingress controller", Notes: []string{
		"for workloads on SKE, an ingress controller behind a Service of type LoadBalancer is the usual replacement",
		"for servers, use stackit_application_load_balancer and move the listener rules across"}}
}

// rules maps AWS resource types to their rule.
var rules map[string]rule

func init() {
	absorbedBy := func(target, note string) rule {
		return func(*ctx, tfplan.Resource) Finding {
			return Finding{Status: Absorbed, Target: target, Notes: []string{note}}
		}
	}
	rules = map[string]rule{
		"aws_vpc":                             vpcRule,
		"aws_subnet":                          subnetRule,
		"aws_internet_gateway":                routingRule,
		"aws_nat_gateway":                     routingRule,
		"aws_route_table":                     routingRule,
		"aws_route_table_association":         routingRule,
		"aws_route":                           routingRule,
		"aws_security_group":                  securityGroupRule,
		"aws_security_group_rule":             standaloneRule,
		"aws_vpc_security_group_ingress_rule": standaloneRule,
		"aws_vpc_security_group_egress_rule":  standaloneRule,
		"aws_key_pair":                        keyPairRule,
		"aws_instance":                        instanceRule,
		"aws_ebs_volume":                      volumeRule,
		"aws_volume_attachment":               volumeAttachmentRule,
		"aws_eip":                             eipRule,
		"aws_db_instance":                     databaseRule,
		"aws_rds_cluster":                     databaseRule,
		"aws_rds_cluster_instance":            absorbedBy("the cluster's Flex instance", "Flex instances size themselves through the flavor, there are no separate cluster instances"),
		"aws_db_subnet_group":                 absorbedBy("network acl", "access is limited with the instance ACL (var.allowed_cidrs) instead of a subnet group"),
		"aws_db_parameter_group":              absorbedBy("Flex defaults", "check custom parameters against what the Flex service lets you change"),
		"aws_elasticache_cluster":             cacheRule,
		"aws_elasticache_replication_group":   cacheRule,
		"aws_elasticache_subnet_group":        absorbedBy("instance ACL", "access is limited with sgw_acl"),
		"aws_s3_bucket":                       bucketRule,
		"aws_eks_cluster":                     clusterRule,
		"aws_eks_node_group":                  absorbedBy("SKE node pool", "became a node pool of the SKE cluster"),
		"aws_eks_addon":                       absorbedBy("SKE", "CoreDNS, kube-proxy and the CNI are managed by SKE"),
		"aws_route53_zone":                    zoneRule,
		"aws_route53_record":                  recordRule,
		"aws_lb":                              loadBalancerRule,
		"aws_alb":                             loadBalancerRule,
		"aws_lb_listener":                     absorbedBy("load balancer", "part of the load balancer migration"),
		"aws_lb_target_group":                 absorbedBy("load balancer", "becomes a target pool of the STACKIT load balancer"),
		"aws_lb_target_group_attachment":      absorbedBy("load balancer", "becomes a target of the STACKIT load balancer"),
		"aws_secretsmanager_secret":           secretRule,
		"aws_secretsmanager_secret_version":   absorbedBy("Secrets Manager", "secret values are copied with the Vault API"),
		"aws_sqs_queue":                       queueRule,
	}
	for _, t := range []string{"versioning", "lifecycle_configuration", "server_side_encryption_configuration",
		"public_access_block", "policy", "cors_configuration", "ownership_controls", "acl", "website_configuration", "notification"} {
		rules["aws_s3_bucket_"+t] = bucketSettingRule
	}
}

// manualByPrefix covers services with no generated equivalent. The note says
// what to use instead.
var manualByPrefix = []struct {
	prefix, target, note string
	status               Status
}{
	{"aws_iam_", "service accounts and role assignments", "IAM works differently on STACKIT: create service accounts and grant project roles (stackit_authorization_project_role_assignment)", Manual},
	{"aws_cloudwatch_", "STACKIT Observability and Logs", "metrics and alerts move to STACKIT Observability (Prometheus and Grafana), logs to STACKIT Logs", Manual},
	{"aws_lambda_", "SKE (Knative) or STACKIT Cloud Foundry", "no functions as a service: package the function as a container and run it on SKE, or on STACKIT Cloud Foundry", Manual},
	{"aws_dynamodb_", "MongoDB Flex or PostgreSQL Flex", "no DynamoDB: MongoDB Flex fits document access, PostgreSQL Flex with JSONB fits key value access with SQL", Manual},
	{"aws_cloudfront_", "stackit_cdn_distribution", "recreate the distribution with stackit_cdn_distribution pointing at the new origin", Manual},
	{"aws_ecr_", "STACKIT Container Registry", "push the images to STACKIT Container Registry (Harbor) and update image references", Manual},
	{"aws_kms_", "stackit_kms_keyring and stackit_kms_key", "keys cannot be exported from AWS KMS: create new keys in STACKIT KMS and re-encrypt", Manual},
	{"aws_acm_", "cert-manager or load balancer certificates", "certificates are reissued: cert-manager with Let's Encrypt on SKE, or uploaded to the load balancer", Manual},
	{"aws_autoscaling_", "SKE node pool autoscaling", "there are no VM autoscaling groups: containerise the workload and let SKE scale the node pool", Manual},
	{"aws_launch_template", "stackit_server", "launch templates become the server definition or a node pool", Manual},
	{"aws_sns_", "RabbitMQ fanout exchanges", "no SNS: publish to a RabbitMQ fanout exchange; e-mail and SMS delivery needs a separate provider", Manual},
	{"aws_wafv2_", "stackit_alb_waf_configuration", "move the rules to the STACKIT application load balancer WAF", Manual},
}

# stackmigrate

Moving from AWS to a European cloud usually starts with one question: how
much of what we run has an equivalent on the new platform, and what is left?
stackmigrate answers it from the Terraform you already have. It reads an AWS
plan, maps every resource to its STACKIT counterpart, scores how much is
covered, and writes a first version of the STACKIT OpenTofu code with the open
points marked as TODO comments.

```sh
terraform plan -out plan.bin && terraform show -json plan.bin > plan.json

stackmigrate assess plan.json                 # readiness report in the terminal
stackmigrate generate -out stackit plan.json  # OpenTofu for STACKIT plus MIGRATION.md
```

## Example

For the sample online shop in [`testdata/shop-plan.json`](testdata/shop-plan.json)
(VPC, security groups, two EC2 instances, RDS PostgreSQL and MySQL, ElastiCache,
S3, EKS with two node groups, Route 53, SQS, Secrets Manager, Lambda,
DynamoDB and a few more):

```
Readiness: 67%   (37 resources: 12 direct, 8 absorbed, 10 partial, 7 manual)
Region:    eu-central-1 -> STACKIT eu01 (Frankfurt to STACKIT EU01 (Germany): same country)

STATUS    AWS RESOURCE                                STACKIT
direct    aws_route53_zone.shop                       stackit_dns_zone.shop
direct    aws_security_group.web                      stackit_security_group.web
absorbed  aws_eks_node_group.general                  SKE node pool
partial   aws_db_instance.orders                      stackit_postgresflex_instance.orders
partial   aws_eks_cluster.main                        stackit_ske_cluster.main
manual    aws_lambda_function.thumbnails              SKE (Knative) or STACKIT Cloud Foundry
...
```

The generated code for the same plan is in [`testdata/golden`](testdata/golden):
[`main.tf`](testdata/golden/main.tf) and the migration report
[`MIGRATION.md`](testdata/golden/MIGRATION.md). A few lines of it:

```hcl
# from aws_db_instance.orders
# TODO: check that flavor 2.8-replica exists: stackit postgresflex options --flavors
resource "stackit_postgresflex_instance" "orders" {
  project_id = var.project_id
  name       = "shop-orders"
  version    = "16"
  flavor_id  = "2.8-replica"
  storage = {
    class = "premium-perf2-stackit"
    size  = 100
  }
  backup_schedule = "30 2 * * *"
  network = {
    acl = var.allowed_cidrs
  }
}
```

## What the statuses mean

| Status | Meaning | Counts toward readiness |
| --- | --- | --- |
| direct | A STACKIT resource was generated and should work as is | fully |
| absorbed | Nothing to create: STACKIT covers it inside another resource or the platform (route tables, node groups, subnet groups) | fully |
| partial | A STACKIT resource was generated, but data has to be copied or a value checked | half |
| manual | Nothing was generated; the note says which STACKIT service to use instead | not at all |

Readiness measures how much of the infrastructure code is covered. It does
not estimate how long a migration takes: copying a database or changing an
application from SQS to AMQP is real work, and those steps are listed in the
notes of each finding.

## What maps to what

| AWS | STACKIT | Status |
| --- | --- | --- |
| VPC, subnets, internet and NAT gateways, route tables | `stackit_network` per subnet, project router | direct / absorbed |
| Security groups and rules (inline, `aws_security_group_rule`, `aws_vpc_security_group_*_rule`) | `stackit_security_group`, `stackit_security_group_rule` | direct |
| EC2 instances | `stackit_server` with a network interface, sized to the closest machine type | partial (image) |
| EBS volumes, attachments, Elastic IPs, key pairs | `stackit_volume`, `stackit_server_volume_attach`, `stackit_public_ip`, `stackit_key_pair` | direct / partial |
| RDS and Aurora PostgreSQL | PostgreSQL Flex | partial (data copy) |
| RDS MySQL and MariaDB | MariaDB | partial (MySQL 8 differences) |
| RDS SQL Server | SQL Server Flex | partial |
| ElastiCache Redis or Valkey | Valkey | partial |
| S3 buckets | Object Storage | direct |
| EKS cluster and node groups | SKE cluster with node pools | partial (workloads) |
| Route 53 zones and records | DNS zones and record sets | direct (alias records manual) |
| Secrets Manager | Secrets Manager (Vault compatible), one instance | partial |
| SQS | RabbitMQ, one broker | partial (AMQP) |
| IAM, CloudWatch, Lambda, DynamoDB, CloudFront, ECR, KMS, ACM, autoscaling, SNS, WAF | suggestions only | manual |

Instance sizes are mapped by vCPU and memory per vCPU, so an `m6i.xlarge`
(4 vCPU, 16 GB) becomes `g3i.4` and a `c6i.2xlarge` (8 vCPU, 16 GB) becomes
`c3i.8`. The machine type list is in
[`internal/catalog`](internal/catalog/catalog.go) and comes from the STACKIT
documentation for EU01.

## How it works

- **Input is the plan JSON, not HCL.** Variables, locals, `count` and
  `for_each` are already resolved there, so the values are what AWS would see.
  Values that only exist after apply (IDs) are unknown in a plan, so
  stackmigrate follows the references in the configuration section instead:
  a security group rule knows its group, a DNS record its zone, an Elastic IP
  its instance.
- **Conservative by design.** A wrong generated resource costs more than a
  missing one. Anything uncertain becomes partial with a TODO, or manual.
  Plans, flavors and versions that depend on what a STACKIT project offers
  carry a TODO with the CLI command to check them.
- **Generated code is checked.** CI plans the real AWS example in
  [`examples/aws-shop`](examples/aws-shop) with the AWS provider and fake
  credentials, runs stackmigrate on it, and runs `tofu fmt -check` and
  `tofu validate` on the output against the real STACKIT provider schema.
- **Never overwrites.** `generate` refuses to write into a directory that
  already has the files, so hand edits are safe.

## Install

```sh
go install github.com/AreejAnjum/stackmigrate/cmd/stackmigrate@latest
```

or with Docker, mounting the directory that holds the plan:

```sh
docker build -t stackmigrate .
docker run --rm -v "$PWD:/work" stackmigrate assess plan.json
```

## Use in CI

`assess -min-readiness N` exits with status 2 when readiness is below N, so a
pipeline can track a migration as AWS code is cleaned up:

```sh
stackmigrate assess -min-readiness 70 plan.json
stackmigrate assess -format json plan.json > readiness.json
```

## Development

```sh
go test ./...
go test ./cmd/stackmigrate -update   # after an intended output change; review the diff
```

The golden files in `testdata/golden` pin the full output for the sample plan.

## Limits

- Only resources in the plan are seen. Things created by hand in the AWS
  console need to be imported into Terraform first.
- Load balancers are reported, not generated: listener and target mapping
  differs too much between the two platforms to do it blindly.
- Data is never moved. The notes name the usual tool for each service
  (pg_dump, rclone, vault kv put).

## License

MIT

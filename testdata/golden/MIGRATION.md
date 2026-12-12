# Migration report

**Readiness: 67%** across 37 resources (12 direct, 8 absorbed, 10 partial, 7 manual).

Region: `eu-central-1` to STACKIT `eu01`. Frankfurt to STACKIT EU01 (Germany): same country.

Readiness counts direct and absorbed resources fully and partial ones half. It measures how much of the infrastructure code is covered, not how long the migration takes: data copies and application changes are listed in the notes.

## Generated, ready to apply (12)

These have a one to one STACKIT resource in `main.tf`.

| AWS resource | STACKIT | Notes |
|---|---|---|
| `aws_eip.app` | stackit_public_ip.app | the address itself changes: update DNS records that point at the old Elastic IP |
| `aws_key_pair.deploy` | stackit_key_pair.deploy |  |
| `aws_route53_record.www` | stackit_dns_record_set.www |  |
| `aws_route53_zone.shop` | stackit_dns_zone.shop | after the records are in place, change the NS records at the registrar to the STACKIT name servers |
| `aws_s3_bucket.assets` | stackit_objectstorage_bucket.assets | STACKIT Object Storage speaks the S3 API: copy objects with rclone or aws s3 sync against the STACKIT endpoint<br>access works with stackit_objectstorage_credentials_group keys instead of IAM policies |
| `aws_security_group.db` | stackit_security_group.db |  |
| `aws_security_group.web` | stackit_security_group.web | the AWS default allow-all egress rule was not copied; check that the STACKIT group's default egress rules match<br>3 rules generated |
| `aws_security_group_rule.db_from_web` | stackit_security_group.db rule |  |
| `aws_subnet.app` | stackit_network.app |  |
| `aws_subnet.data` | stackit_network.data |  |
| `aws_volume_attachment.uploads` | stackit_server_volume_attach.uploads |  |
| `module.analytics.aws_s3_bucket.exports` | stackit_objectstorage_bucket.analytics_exports | STACKIT Object Storage speaks the S3 API: copy objects with rclone or aws s3 sync against the STACKIT endpoint<br>access works with stackit_objectstorage_credentials_group keys instead of IAM policies |

## Not needed on STACKIT (8)

STACKIT covers these as part of another resource or the platform.

| AWS resource | STACKIT | Notes |
|---|---|---|
| `aws_db_subnet_group.main` | network acl | access is limited with the instance ACL (var.allowed_cidrs) instead of a subnet group |
| `aws_eks_node_group.batch` | SKE node pool | became a node pool of the SKE cluster |
| `aws_eks_node_group.general` | SKE node pool | became a node pool of the SKE cluster |
| `aws_internet_gateway.gw` | project router | routed STACKIT networks get internet access through the project router, no separate gateway or route table is needed |
| `aws_lb_target_group.app` | load balancer | becomes a target pool of the STACKIT load balancer |
| `aws_route_table.public` | project router | routed STACKIT networks get internet access through the project router, no separate gateway or route table is needed |
| `aws_vpc.main` | stackit_network (per subnet) | STACKIT has no VPC object to create here: each AWS subnet becomes a routed stackit_network in the project<br>address space 10.20.0.0/16 is kept in the subnet prefixes |
| `random_password.db` | unchanged | not an AWS resource, keep it as it is |

## Generated, needs follow-up (10)

These are in `main.tf`, but data has to be copied or a value checked. Look for `TODO` comments.

| AWS resource | STACKIT | Notes |
|---|---|---|
| `aws_db_instance.legacy_crm` | stackit_mariadb_instance.legacy_crm | STACKIT offers MariaDB, not MySQL: test the application against MariaDB 10.11 (JSON functions, roles and some MySQL 8 syntax differ)<br>copy the data with mysqldump or mariadb-dump<br>plan stackit-mariadb-1.2.10-single is the smallest; pick the plan that matches db.t3.medium: stackit mariadb plans |
| `aws_db_instance.orders` | stackit_postgresflex_instance.orders | db.m6g.large -> PostgreSQL Flex 2.8-replica<br>copy the data with pg_dump and pg_restore, or with logical replication for little downtime<br>check the extensions you use against the ones PostgreSQL Flex offers<br>check that flavor 2.8-replica exists: stackit postgresflex options --flavors |
| `aws_ebs_volume.uploads` | stackit_volume.uploads | data is not copied: snapshot the EBS volume, export it and import it, or copy at file level |
| `aws_eks_cluster.main` | stackit_ske_cluster.main | SKE cluster names are at most 11 characters: "shop-production-eks" becomes "shop-prod"<br>node group batch scales to zero on AWS; the SKE pool keeps at least one node<br>node group batch: c6i.2xlarge -> c3i.8, 1 to 4 nodes<br>node group general: m6i.xlarge -> g3i.4, 3 to 6 nodes<br>SKE picks a supported Kubernetes version and keeps it updated in the maintenance window<br>workloads move with their manifests; replace EBS storage classes, the AWS load balancer controller and IAM roles for service accounts |
| `aws_elasticache_replication_group.sessions` | stackit_valkey_instance.sessions | Valkey speaks the Redis protocol: clients keep working, only the endpoint and credentials change<br>cache contents are not migrated; a cold cache refills on its own<br>pick the plan and version for cache.t4g.small: stackit valkey plans |
| `aws_instance.app[0]` | stackit_server.app_0 | m6i.xlarge (4 vCPU, 16 GB) -> g3i.4 (4 vCPU, 16 GB)<br>AMIs do not exist on STACKIT: set var.image_id to a STACKIT image (stackit image list) or import your own<br>the instance has user data; copy the cloud-init script into user_data (the plan only contains its hash) |
| `aws_instance.app[1]` | stackit_server.app_1 | m6i.xlarge (4 vCPU, 16 GB) -> g3i.4 (4 vCPU, 16 GB)<br>AMIs do not exist on STACKIT: set var.image_id to a STACKIT image (stackit image list) or import your own<br>the instance has user data; copy the cloud-init script into user_data (the plan only contains its hash) |
| `aws_secretsmanager_secret.db_password` | stackit_secretsmanager_instance.secrets | STACKIT Secrets Manager is Vault compatible: write the values with vault kv put, the plan never contains them<br>applications switch from the AWS SDK to a Vault client or the External Secrets Operator |
| `aws_secretsmanager_secret.stripe` | stackit_secretsmanager_instance.secrets | STACKIT Secrets Manager is Vault compatible: write the values with vault kv put, the plan never contains them<br>applications switch from the AWS SDK to a Vault client or the External Secrets Operator |
| `aws_sqs_queue.orders` | stackit_rabbitmq_instance.messaging | queue shop-orders is declared by the application over AMQP, not in Terraform<br>code changes from the SQS API to an AMQP client; visibility timeout becomes ack plus redelivery |

## Needs a decision (7)

Nothing was generated for these. Each note suggests the STACKIT service to use.

| AWS resource | STACKIT | Notes |
|---|---|---|
| `aws_cloudwatch_log_group.app` | STACKIT Observability and Logs | metrics and alerts move to STACKIT Observability (Prometheus and Grafana), logs to STACKIT Logs |
| `aws_dynamodb_table.carts` | MongoDB Flex or PostgreSQL Flex | no DynamoDB: MongoDB Flex fits document access, PostgreSQL Flex with JSONB fits key value access with SQL |
| `aws_iam_role.eks` | service accounts and role assignments | IAM works differently on STACKIT: create service accounts and grant project roles (stackit_authorization_project_role_assignment) |
| `aws_lambda_function.thumbnails` | SKE (Knative) or STACKIT Cloud Foundry | no functions as a service: package the function as a container and run it on SKE, or on STACKIT Cloud Foundry |
| `aws_lb.public` | stackit_application_load_balancer or an ingress controller | for workloads on SKE, an ingress controller behind a Service of type LoadBalancer is the usual replacement<br>for servers, use stackit_application_load_balancer and move the listener rules across |
| `aws_route53_record.apex` | stackit_dns_record_set | alias records are AWS specific: point an A record at the STACKIT load balancer IP, or a CNAME at its host name |
| `aws_s3_bucket_versioning.assets` | S3 API on STACKIT | bucket versioning is not part of the STACKIT provider; set it through the S3 API against the STACKIT endpoint if it is supported there |


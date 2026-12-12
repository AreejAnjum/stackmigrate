# from aws_subnet.app
resource "stackit_network" "app" {
  project_id  = var.project_id
  name        = "shop-app"
  routed      = true
  ipv4_prefix = "10.20.1.0/24"
}

# from aws_subnet.data
resource "stackit_network" "data" {
  project_id  = var.project_id
  name        = "shop-data"
  routed      = true
  ipv4_prefix = "10.20.2.0/24"
}

# from aws_security_group.db
resource "stackit_security_group" "db" {
  project_id = var.project_id
  name       = "shop-db"
}

# from aws_security_group.web
resource "stackit_security_group" "web" {
  project_id  = var.project_id
  name        = "shop-web"
  description = "HTTPS from the internet"
}

# from aws_security_group.web
resource "stackit_security_group_rule" "web_ingress" {
  project_id        = var.project_id
  security_group_id = stackit_security_group.web.security_group_id
  direction         = "ingress"
  description       = "HTTPS"
  protocol = {
    name = "tcp"
  }
  port_range = {
    min = 443
    max = 443
  }
  ip_range = "0.0.0.0/0"
}

# from aws_security_group.web
resource "stackit_security_group_rule" "web_ingress_2" {
  project_id        = var.project_id
  security_group_id = stackit_security_group.web.security_group_id
  direction         = "ingress"
  description       = "HTTPS"
  protocol = {
    name = "tcp"
  }
  port_range = {
    min = 443
    max = 443
  }
  ether_type = "IPv6"
  ip_range   = "::/0"
}

# from aws_security_group.web
resource "stackit_security_group_rule" "web_ingress_3" {
  project_id        = var.project_id
  security_group_id = stackit_security_group.web.security_group_id
  direction         = "ingress"
  description       = "SSH from office"
  protocol = {
    name = "tcp"
  }
  port_range = {
    min = 22
    max = 22
  }
  ip_range = "198.51.100.0/24"
}

# from aws_key_pair.deploy
resource "stackit_key_pair" "deploy" {
  name       = "shop-deploy"
  public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJq0dYf0bVZ6S3Xq4q5n9yYt0m3sQhQ8Gx3o2s2b7m1P deploy@shop"
}

# from aws_route53_zone.shop
resource "stackit_dns_zone" "shop" {
  project_id = var.project_id
  name       = "shop.example.de"
  dns_name   = "shop.example.de"
}

# from aws_eks_cluster.main
resource "stackit_ske_cluster" "main" {
  project_id = var.project_id
  name       = "shop-prod"
  node_pools = [{
    name               = "batch"
    machine_type       = "c3i.8"
    os_name            = "flatcar"
    minimum            = 1
    maximum            = 4
    availability_zones = ["eu01-1"]
    max_surge          = 1
    max_unavailable    = 0
    }, {
    name               = "general"
    machine_type       = "g3i.4"
    os_name            = "flatcar"
    minimum            = 3
    maximum            = 6
    availability_zones = ["eu01-1", "eu01-2", "eu01-3"]
    max_surge          = 3
    max_unavailable    = 0
  }]
  maintenance = {
    enable_kubernetes_version_updates    = true
    enable_machine_image_version_updates = true
    start                                = "01:00:00Z"
    end                                  = "03:00:00Z"
  }
}

# from aws_instance.app[0]
resource "stackit_network_interface" "app_0" {
  project_id         = var.project_id
  network_id         = stackit_network.app.network_id
  security_group_ids = [stackit_security_group.web.security_group_id]
}

# from aws_instance.app[0]
# TODO: AMIs do not exist on STACKIT: set var.image_id to a STACKIT image (stackit image list) or import your own
# TODO: the instance has user data; copy the cloud-init script into user_data (the plan only contains its hash)
resource "stackit_server" "app_0" {
  project_id        = var.project_id
  name              = "shop-app-0"
  machine_type      = "g3i.4"
  availability_zone = "eu01-1"
  boot_volume = {
    size                  = 50
    source_type           = "image"
    source_id             = var.image_id
    delete_on_termination = true
  }
  network_interfaces = [stackit_network_interface.app_0.network_interface_id]
  keypair_name       = stackit_key_pair.deploy.name
}

# from aws_instance.app[1]
resource "stackit_network_interface" "app_1" {
  project_id         = var.project_id
  network_id         = stackit_network.app.network_id
  security_group_ids = [stackit_security_group.web.security_group_id]
}

# from aws_instance.app[1]
# TODO: AMIs do not exist on STACKIT: set var.image_id to a STACKIT image (stackit image list) or import your own
# TODO: the instance has user data; copy the cloud-init script into user_data (the plan only contains its hash)
resource "stackit_server" "app_1" {
  project_id        = var.project_id
  name              = "shop-app-1"
  machine_type      = "g3i.4"
  availability_zone = "eu01-2"
  boot_volume = {
    size                  = 50
    source_type           = "image"
    source_id             = var.image_id
    delete_on_termination = true
  }
  network_interfaces = [stackit_network_interface.app_1.network_interface_id]
  keypair_name       = stackit_key_pair.deploy.name
}

# from aws_ebs_volume.uploads
resource "stackit_volume" "uploads" {
  project_id        = var.project_id
  name              = "shop-uploads"
  availability_zone = "eu01-1"
  size              = 200
}

# from aws_db_instance.legacy_crm
# TODO: plan stackit-mariadb-1.2.10-single is the smallest; pick the plan that matches db.t3.medium: stackit mariadb plans
resource "stackit_mariadb_instance" "legacy_crm" {
  project_id = var.project_id
  name       = "crm"
  version    = "10.11"
  plan_name  = "stackit-mariadb-1.2.10-single"
  parameters = {
    sgw_acl = join(",", var.allowed_cidrs)
  }
}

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

# from aws_eip.app
resource "stackit_public_ip" "app" {
  project_id           = var.project_id
  network_interface_id = stackit_network_interface.app_0.network_interface_id
}

# from aws_elasticache_replication_group.sessions
# TODO: pick the plan and version for cache.t4g.small: stackit valkey plans
resource "stackit_valkey_instance" "sessions" {
  project_id = var.project_id
  name       = "sessions"
  version    = "8"
  plan_name  = "stackit-keyvalue-1.2.10-replica"
  parameters = {
    sgw_acl = join(",", var.allowed_cidrs)
  }
}

# from aws_route53_record.www
resource "stackit_dns_record_set" "www" {
  project_id = var.project_id
  zone_id    = stackit_dns_zone.shop.zone_id
  name       = "www.shop.example.de"
  type       = "CNAME"
  records    = ["shop.example.de"]
  ttl        = 300
}

# from aws_s3_bucket.assets
resource "stackit_objectstorage_bucket" "assets" {
  project_id = var.project_id
  name       = "shop-assets-prod"
}

# from aws_secretsmanager_secret.db_password (one instance for all secrets)
resource "stackit_secretsmanager_instance" "secrets" {
  project_id = var.project_id
  name       = "secrets"
}

# from aws_security_group_rule.db_from_web
resource "stackit_security_group_rule" "db_db_from_web" {
  project_id        = var.project_id
  security_group_id = stackit_security_group.db.security_group_id
  direction         = "ingress"
  description       = "PostgreSQL from the app servers"
  protocol = {
    name = "tcp"
  }
  port_range = {
    min = 5432
    max = 5432
  }
  remote_security_group_id = stackit_security_group.web.security_group_id
}

# from aws_sqs_queue.orders (one broker for all queues)
resource "stackit_rabbitmq_instance" "messaging" {
  project_id = var.project_id
  name       = "messaging"
  version    = "4.1"
  plan_name  = "stackit-rabbitmq-1.2.10-replica"
  parameters = {
    sgw_acl = join(",", var.allowed_cidrs)
  }
}

# from aws_volume_attachment.uploads
resource "stackit_server_volume_attach" "uploads" {
  project_id = var.project_id
  server_id  = stackit_server.app_0.server_id
  volume_id  = stackit_volume.uploads.volume_id
}

# from module.analytics.aws_s3_bucket.exports
resource "stackit_objectstorage_bucket" "analytics_exports" {
  project_id = var.project_id
  name       = "shop-analytics-exports"
}

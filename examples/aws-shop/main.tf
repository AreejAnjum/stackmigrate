# A small online shop on AWS, used to test stackmigrate end to end in CI:
#
#   tofu init && tofu plan -refresh=false -out plan.bin && tofu show -json plan.bin > plan.json
#   stackmigrate generate -out stackit plan.json
#
# The provider is configured with fake credentials and every account lookup
# switched off, so `plan` runs without an AWS account. Never apply this.

terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

provider "aws" {
  region                      = "eu-central-1"
  access_key                  = "AKIAEXAMPLEEXAMPLE00"
  secret_key                  = "example-only-not-a-real-secret-key-000000"
  skip_credentials_validation = true
  skip_requesting_account_id  = true
  skip_metadata_api_check     = true
  skip_region_validation      = true
}

locals {
  tags = { team = "shop" }
}

resource "aws_vpc" "main" {
  cidr_block           = "10.20.0.0/16"
  enable_dns_hostnames = true
  tags                 = merge(local.tags, { Name = "shop-vpc" })
}

resource "aws_subnet" "app" {
  vpc_id            = aws_vpc.main.id
  cidr_block        = "10.20.1.0/24"
  availability_zone = "eu-central-1a"
  tags              = merge(local.tags, { Name = "shop-app" })
}

resource "aws_subnet" "data" {
  vpc_id            = aws_vpc.main.id
  cidr_block        = "10.20.2.0/24"
  availability_zone = "eu-central-1b"
  tags              = merge(local.tags, { Name = "shop-data" })
}

resource "aws_internet_gateway" "gw" {
  vpc_id = aws_vpc.main.id
}

resource "aws_security_group" "web" {
  name        = "shop-web"
  description = "HTTPS from the internet"
  vpc_id      = aws_vpc.main.id

  ingress {
    description      = "HTTPS"
    from_port        = 443
    to_port          = 443
    protocol         = "tcp"
    cidr_blocks      = ["0.0.0.0/0"]
    ipv6_cidr_blocks = ["::/0"]
  }

  ingress {
    description = "SSH from office"
    from_port   = 22
    to_port     = 22
    protocol    = "tcp"
    cidr_blocks = ["198.51.100.0/24"]
  }

  egress {
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
  }
}

resource "aws_security_group" "db" {
  name   = "shop-db"
  vpc_id = aws_vpc.main.id
}

resource "aws_vpc_security_group_ingress_rule" "db_from_web" {
  security_group_id            = aws_security_group.db.id
  referenced_security_group_id = aws_security_group.web.id
  ip_protocol                  = "tcp"
  from_port                    = 5432
  to_port                      = 5432
  description                  = "PostgreSQL from the app servers"
}

resource "aws_key_pair" "deploy" {
  key_name   = "shop-deploy"
  public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJq0dYf0bVZ6S3Xq4q5n9yYt0m3sQhQ8Gx3o2s2b7m1P deploy@shop"
}

resource "aws_instance" "app" {
  count                  = 2
  ami                    = "ami-0a1b2c3d4e5f67890"
  instance_type          = "m6i.xlarge"
  subnet_id              = aws_subnet.app.id
  vpc_security_group_ids = [aws_security_group.web.id]
  key_name               = aws_key_pair.deploy.key_name
  availability_zone      = "eu-central-1a"

  root_block_device {
    volume_size = 50
    volume_type = "gp3"
  }

  tags = merge(local.tags, { Name = "shop-app-${count.index}" })
}

resource "aws_eip" "app" {
  domain   = "vpc"
  instance = aws_instance.app[0].id
}

resource "aws_ebs_volume" "uploads" {
  availability_zone = "eu-central-1a"
  size              = 200
  type              = "gp3"
  tags              = merge(local.tags, { Name = "shop-uploads" })
}

resource "aws_volume_attachment" "uploads" {
  device_name = "/dev/sdf"
  instance_id = aws_instance.app[0].id
  volume_id   = aws_ebs_volume.uploads.id
}

resource "aws_db_subnet_group" "main" {
  name       = "shop-db"
  subnet_ids = [aws_subnet.app.id, aws_subnet.data.id]
}

resource "aws_db_instance" "orders" {
  identifier                  = "shop-orders"
  engine                      = "postgres"
  engine_version              = "16.4"
  instance_class              = "db.m6g.large"
  allocated_storage           = 100
  multi_az                    = true
  backup_window               = "02:30-03:30"
  backup_retention_period     = 14
  username                    = "shop"
  manage_master_user_password = true
  db_subnet_group_name        = aws_db_subnet_group.main.name
  vpc_security_group_ids      = [aws_security_group.db.id]
  skip_final_snapshot         = true
}

resource "aws_elasticache_replication_group" "sessions" {
  replication_group_id = "shop-sessions"
  description          = "session store"
  engine               = "redis"
  node_type            = "cache.t4g.small"
  num_cache_clusters   = 2
}

resource "aws_s3_bucket" "assets" {
  bucket = "shop-assets-prod"
  tags   = merge(local.tags, { Name = "shop-assets" })
}

resource "aws_s3_bucket_versioning" "assets" {
  bucket = aws_s3_bucket.assets.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_iam_role" "eks" {
  name = "shop-eks-cluster"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "eks.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_eks_cluster" "main" {
  name     = "shop-production-eks"
  role_arn = aws_iam_role.eks.arn

  vpc_config {
    subnet_ids = [aws_subnet.app.id, aws_subnet.data.id]
  }
}

resource "aws_eks_node_group" "general" {
  cluster_name    = aws_eks_cluster.main.name
  node_group_name = "general"
  node_role_arn   = aws_iam_role.eks.arn
  subnet_ids      = [aws_subnet.app.id, aws_subnet.data.id]
  instance_types  = ["m6i.xlarge"]

  scaling_config {
    min_size     = 3
    max_size     = 6
    desired_size = 3
  }
}

resource "aws_route53_zone" "shop" {
  name = "shop.example.de"
}

resource "aws_route53_record" "www" {
  zone_id = aws_route53_zone.shop.zone_id
  name    = "www.shop.example.de"
  type    = "CNAME"
  ttl     = 300
  records = ["shop.example.de"]
}

resource "aws_secretsmanager_secret" "stripe" {
  name = "shop/stripe-api-key"
}

resource "aws_sqs_queue" "orders" {
  name                       = "shop-orders"
  visibility_timeout_seconds = 60
}

resource "aws_dynamodb_table" "carts" {
  name         = "shop-carts"
  billing_mode = "PAY_PER_REQUEST"
  hash_key     = "cart_id"

  attribute {
    name = "cart_id"
    type = "S"
  }
}

# The managed data services of one environment, each optional: RDS for
# PostgreSQL, ElastiCache (Valkey) and DocumentDB, in the environment's
# private subnets.
#
# On Cotton Cloud each runs as a container on the VPC's network: pods reach
# them at the endpoints below, the Mac through `cotton endpoints`.
#
# A database can start from a snapshot (snapshot_identifier: an ephemeral
# dev restored from a prod snapshot) or, on Cotton Cloud, be seeded from a
# dump in its seed directory (seed: a SQL file for PostgreSQL, a mongodump
# archive for DocumentDB), through the cotton.cloud/seed tag.

terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
    random = {
      source  = "hashicorp/random"
      version = "~> 3.6"
    }
  }
}

variable "name" {
  type = string
}

variable "subnet_ids" {
  type = list(string)
}

variable "client_security_group_id" {
  description = "The group of the databases' clients: the cluster's, which EKS gives its nodes."
  type        = string
}

variable "postgres" {
  type = object({
    engine_version          = optional(string, "17")
    instance_class          = optional(string, "db.t4g.micro")
    allocated_storage       = optional(number, 20)
    db_name                 = optional(string)
    username                = optional(string, "app")
    backup_retention_period = optional(number, 7)
    deletion_protection     = optional(bool, false)
    snapshot_identifier     = optional(string)
    seed                    = optional(string)
  })
  default = null
}

variable "cache" {
  type = object({
    engine             = optional(string, "valkey")
    engine_version     = optional(string, "8.0")
    node_type          = optional(string, "cache.t4g.micro")
    num_cache_clusters = optional(number, 1)
  })
  default = null
}

variable "docdb" {
  type = object({
    engine_version      = optional(string, "5.0.0")
    instance_class      = optional(string, "db.t4g.medium")
    instances           = optional(number, 1)
    username            = optional(string, "app")
    snapshot_identifier = optional(string)
    seed                = optional(string)
  })
  default = null
}

variable "skip_final_snapshot" {
  description = "Delete databases without a final snapshot (ephemeral environments)."
  type        = bool
  default     = true
}

# --- Security groups ---

# One per database, open to its clients on its port only. The VPC's default
# group, which a database gets otherwise, would have to let everything in.
locals {
  ports = merge(
    var.postgres == null ? {} : { postgres = 5432 },
    var.cache == null ? {} : { cache = 6379 },
    var.docdb == null ? {} : { docdb = 27017 },
  )
}

data "aws_subnet" "first" {
  id = var.subnet_ids[0]
}

resource "aws_security_group" "database" {
  for_each = local.ports

  name        = "${var.name}-${each.key}"
  description = "${var.name}-${each.key}: its clients"
  vpc_id      = data.aws_subnet.first.vpc_id
  tags        = { Name = "${var.name}-${each.key}" }
}

resource "aws_vpc_security_group_ingress_rule" "clients" {
  for_each = local.ports

  security_group_id            = aws_security_group.database[each.key].id
  description                  = "Nodes of the cluster"
  referenced_security_group_id = var.client_security_group_id
  ip_protocol                  = "tcp"
  from_port                    = each.value
  to_port                      = each.value
}

# --- RDS for PostgreSQL ---

resource "random_password" "postgres" {
  count   = var.postgres == null ? 0 : 1
  length  = 32
  special = false
}

resource "aws_db_subnet_group" "this" {
  count      = var.postgres == null ? 0 : 1
  name       = "${var.name}-postgres"
  subnet_ids = var.subnet_ids
}

resource "aws_db_instance" "postgres" {
  count = var.postgres == null ? 0 : 1

  identifier                = "${var.name}-postgres"
  engine                    = "postgres"
  engine_version            = var.postgres.engine_version
  instance_class            = var.postgres.instance_class
  allocated_storage         = var.postgres.allocated_storage
  db_name                   = var.postgres.db_name
  username                  = var.postgres.username
  password                  = random_password.postgres[0].result
  db_subnet_group_name      = aws_db_subnet_group.this[0].name
  vpc_security_group_ids    = [aws_security_group.database["postgres"].id]
  backup_retention_period   = var.postgres.backup_retention_period
  deletion_protection       = var.postgres.deletion_protection
  storage_encrypted         = true
  skip_final_snapshot       = var.skip_final_snapshot
  final_snapshot_identifier = var.skip_final_snapshot ? null : "${var.name}-postgres-final-${formatdate("YYYYMMDDhhmm", plantimestamp())}"
  snapshot_identifier       = var.postgres.snapshot_identifier

  tags = var.postgres.seed == null ? {} : { "cotton.cloud/seed" = var.postgres.seed }

  lifecycle {
    ignore_changes = [final_snapshot_identifier, snapshot_identifier]
  }
}

# --- ElastiCache ---

resource "aws_elasticache_subnet_group" "this" {
  count      = var.cache == null ? 0 : 1
  name       = "${var.name}-cache"
  subnet_ids = var.subnet_ids
}

resource "aws_elasticache_replication_group" "cache" {
  count = var.cache == null ? 0 : 1

  replication_group_id       = "${var.name}-cache"
  description                = "${var.name} cache"
  engine                     = var.cache.engine
  engine_version             = var.cache.engine_version
  node_type                  = var.cache.node_type
  num_cache_clusters         = var.cache.num_cache_clusters
  automatic_failover_enabled = var.cache.num_cache_clusters > 1
  port                       = 6379
  subnet_group_name          = aws_elasticache_subnet_group.this[0].name
  security_group_ids         = [aws_security_group.database["cache"].id]
  at_rest_encryption_enabled = true
}

# --- DocumentDB ---

resource "random_password" "docdb" {
  count   = var.docdb == null ? 0 : 1
  length  = 32
  special = false
}

resource "aws_docdb_subnet_group" "this" {
  count      = var.docdb == null ? 0 : 1
  name       = "${var.name}-docdb"
  subnet_ids = var.subnet_ids
}

resource "aws_docdb_cluster" "this" {
  count = var.docdb == null ? 0 : 1

  cluster_identifier        = "${var.name}-docdb"
  engine                    = "docdb"
  engine_version            = var.docdb.engine_version
  master_username           = var.docdb.username
  master_password           = random_password.docdb[0].result
  db_subnet_group_name      = aws_docdb_subnet_group.this[0].name
  vpc_security_group_ids    = [aws_security_group.database["docdb"].id]
  storage_encrypted         = true
  skip_final_snapshot       = var.skip_final_snapshot
  final_snapshot_identifier = var.skip_final_snapshot ? null : "${var.name}-docdb-final-${formatdate("YYYYMMDDhhmm", plantimestamp())}"
  snapshot_identifier       = var.docdb.snapshot_identifier

  tags = var.docdb.seed == null ? {} : { "cotton.cloud/seed" = var.docdb.seed }

  lifecycle {
    ignore_changes = [final_snapshot_identifier, snapshot_identifier]
  }
}

resource "aws_docdb_cluster_instance" "this" {
  count = var.docdb == null ? 0 : var.docdb.instances

  identifier         = "${var.name}-docdb-${count.index}"
  cluster_identifier = aws_docdb_cluster.this[0].id
  instance_class     = var.docdb.instance_class
}

# --- outputs ---

output "postgres" {
  value = var.postgres == null ? null : {
    address  = aws_db_instance.postgres[0].address
    port     = aws_db_instance.postgres[0].port
    username = aws_db_instance.postgres[0].username
    password = random_password.postgres[0].result
  }
  sensitive = true
}

output "cache" {
  value = var.cache == null ? null : {
    address = aws_elasticache_replication_group.cache[0].primary_endpoint_address
    port    = aws_elasticache_replication_group.cache[0].port
  }
}

output "docdb" {
  value = var.docdb == null ? null : {
    address  = aws_docdb_cluster.this[0].endpoint
    port     = aws_docdb_cluster.this[0].port
    username = aws_docdb_cluster.this[0].master_username
    password = random_password.docdb[0].result
  }
  sensitive = true
}

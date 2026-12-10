terraform {
  required_version = ">= 1.6"
}

variable "region" {
  type    = string
  default = "eu-west-1"
}

# A bucket.
resource "aws_s3_bucket" "logs" {
  bucket = "acme-logs"
  tags = {
    env = "prod"
  }
}

module "net" {
  source = "./modules/net"
  cidr   = "10.0.0.0/16"
}

resource "kubernetes_deployment" "shop" {
  spec {
    template {
      spec {
        container {
          image = "ghcr.io/acme/shop:2.0"
        }
      }
    }
  }
}

locals {
  policy = <<-EOT
    { "a": 1 }
  EOT
  name = "shop"
}

output "bucket" {
  value = aws_s3_bucket.logs.id
}

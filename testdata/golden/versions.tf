terraform {
  required_version = ">= 1.8"
  required_providers {
    stackit = {
      source  = "stackitcloud/stackit"
      version = "~> 0.94"
    }
  }
}

provider "stackit" {
  default_region = "eu01"
  # Credentials come from STACKIT_SERVICE_ACCOUNT_KEY_PATH or `stackit auth login`.
}

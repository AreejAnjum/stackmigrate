variable "project_id" {
  description = "STACKIT project ID."
  type        = string
}

variable "image_id" {
  description = "STACKIT image for the servers, see `stackit image list`."
  type        = string
}

variable "allowed_cidrs" {
  description = "Networks allowed to reach the databases, for example the SKE cluster's egress ranges."
  type        = list(string)
  default     = []
}

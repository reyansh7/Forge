variable "confirm_apply" {
  type        = string
  default     = ""
  description = "Must be create-always-free-vm before any instance is planned for create. Leave empty."
}

variable "compartment_ocid" {
  type        = string
  description = "Compartment that will own the VM. Not a secret, but do not commit a tfvars file that also holds keys."
}

variable "availability_domain" {
  type        = string
  description = "Home-region availability domain name, for example kIdk:AP-MUMBAI-1-AD-1. Always Free Ampere is home-region only."
}

variable "image_ocid" {
  type        = string
  description = "Ubuntu LTS aarch64 image OCID from the tenancy's home region. Do not reuse an AMD64 image OCID."
}

variable "ssh_public_key" {
  type        = string
  description = "One OpenSSH public key line. The private key stays off this machine's git repo."
}

variable "ssh_cidr" {
  type        = string
  description = "Your current public IP as a /32. Port 22 is not open to 0.0.0.0/0."

  validation {
    condition     = can(cidrnetmask(var.ssh_cidr)) && var.ssh_cidr != "0.0.0.0/0"
    error_message = "ssh_cidr must be a CIDR other than 0.0.0.0/0."
  }
}

variable "ocpus" {
  type        = number
  default     = 2
  description = "Always Free Ampere A1 is 2 OCPUs total for the tenancy, not per instance."

  validation {
    condition     = var.ocpus >= 1 && var.ocpus <= 2
    error_message = "Keep ocpus within the Always Free total of 2."
  }
}

variable "memory_gbs" {
  type        = number
  default     = 12
  description = "Always Free Ampere A1 is 12 GB total for the tenancy."

  validation {
    condition     = var.memory_gbs >= 1 && var.memory_gbs <= 12
    error_message = "Keep memory_gbs within the Always Free total of 12."
  }
}

variable "boot_volume_gbs" {
  type        = number
  default     = 100
  description = "Counts toward the 200 GB Always Free block storage pool, shared with every other boot and data volume. A boot volume can grow later but cannot shrink."

  validation {
    condition     = var.boot_volume_gbs >= 50 && var.boot_volume_gbs <= 100
    error_message = "Use 50 to 100 GB so one VM does not consume the entire 200 GB Always Free pool."
  }
}

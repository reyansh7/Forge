# Oracle Always Free host for the existing Forge control plane.
# This directory does not apply itself. confirm_apply must be set on
# purpose, and even then the operator runs terraform, not Forge.

terraform {
  required_version = ">= 1.5.0"

  required_providers {
    oci = {
      source  = "oracle/oci"
      version = "~> 6.0"
    }
  }
}

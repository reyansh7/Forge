provider "oci" {
  # Auth comes from the operator's OCI CLI config (~/.oci/config) or
  # environment variables. This file has no tenancy key.
}

resource "oci_core_vcn" "forge" {
  compartment_id = var.compartment_ocid
  cidr_blocks    = ["10.0.0.0/16"]
  display_name   = "forge"
  dns_label      = "forge"
}

resource "oci_core_internet_gateway" "forge" {
  compartment_id = var.compartment_ocid
  vcn_id         = oci_core_vcn.forge.id
  display_name   = "forge-igw"
  enabled        = true
}

resource "oci_core_route_table" "public" {
  compartment_id = var.compartment_ocid
  vcn_id         = oci_core_vcn.forge.id
  display_name   = "forge-public"

  route_rules {
    network_entity_id = oci_core_internet_gateway.forge.id
    destination       = "0.0.0.0/0"
    destination_type  = "CIDR_BLOCK"
  }
}

# No NAT Gateway. The VM has a public IP and reaches the internet
# through the internet gateway. Adding a NAT Gateway can be billed.

resource "oci_core_security_list" "forge" {
  compartment_id = var.compartment_ocid
  vcn_id         = oci_core_vcn.forge.id
  display_name   = "forge-public"

  egress_security_rules {
    protocol    = "all"
    destination = "0.0.0.0/0"
  }

  ingress_security_rules {
    protocol = "6"
    source   = "0.0.0.0/0"
    tcp_options {
      min = 80
      max = 80
    }
  }

  ingress_security_rules {
    protocol = "6"
    source   = "0.0.0.0/0"
    tcp_options {
      min = 443
      max = 443
    }
  }

  ingress_security_rules {
    protocol = "6"
    source   = var.ssh_cidr
    tcp_options {
      min = 22
      max = 22
    }
  }
}

resource "oci_core_subnet" "public" {
  compartment_id             = var.compartment_ocid
  vcn_id                     = oci_core_vcn.forge.id
  cidr_block                 = "10.0.1.0/24"
  display_name               = "forge-public"
  dns_label                  = "public"
  route_table_id             = oci_core_route_table.public.id
  security_list_ids          = [oci_core_security_list.forge.id]
  prohibit_public_ip_on_vnic = false
}

resource "oci_core_instance" "forge" {
  compartment_id      = var.compartment_ocid
  availability_domain = var.availability_domain
  display_name        = "forge"
  shape               = "VM.Standard.A1.Flex"

  shape_config {
    ocpus         = var.ocpus
    memory_in_gbs = var.memory_gbs
  }

  source_details {
    source_type             = "image"
    source_id               = var.image_ocid
    boot_volume_size_in_gbs = var.boot_volume_gbs
    # Balanced, the default for boot volumes, written out so the plan
    # shows it and a change to it cannot pass unnoticed.
    boot_volume_vpus_per_gb = "10"
  }

  create_vnic_details {
    subnet_id        = oci_core_subnet.public.id
    assign_public_ip = true
    hostname_label   = "forge"
  }

  metadata = {
    ssh_authorized_keys = var.ssh_public_key
    user_data           = base64encode(file("${path.module}/cloud-init.yaml"))
  }

  lifecycle {
    precondition {
      condition     = var.confirm_apply == "create-always-free-vm"
      error_message = "Refusing to create a VM. Set confirm_apply = \"create-always-free-vm\" only after you have reviewed the tenancy limits and accepted that this creates a real instance."
    }
  }
}

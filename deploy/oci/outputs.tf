output "public_ip" {
  value       = oci_core_instance.forge.public_ip
  description = "Address for the A records. Null until the instance exists."
}

output "instance_id" {
  value = oci_core_instance.forge.id
}

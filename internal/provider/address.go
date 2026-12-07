package provider

// Address is the provider's source address in the Terraform Registry. main.go
// serves the provider under it, and it is the key of any dev_overrides entry
// that points Terraform at a local build; consumers write it as
// "emberstack/synology" in required_providers.
const Address = "registry.terraform.io/emberstack/synology"

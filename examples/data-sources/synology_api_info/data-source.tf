data "synology_api_info" "auth" {
  names = ["SYNO.API.Auth", "SYNO.Docker.Project"]
}

output "auth_max_version" {
  value = data.synology_api_info.auth.apis["SYNO.API.Auth"].max_version
}

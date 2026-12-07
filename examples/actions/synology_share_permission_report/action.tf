action "synology_share_permission_report" "audit" {
  config {
    shares    = ["media", "docker"]
    save_path = "/reports/permissions"
  }
}

# Run it with: terraform apply -invoke=action.synology_share_permission_report.audit

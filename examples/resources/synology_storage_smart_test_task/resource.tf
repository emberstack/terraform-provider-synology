# A quick test of every drive, each Sunday at midnight.
resource "synology_storage_smart_test_task" "quick" {
  name = "S.M.A.R.T. Quick"
  type = "quick"

  schedule = {
    frequency    = "weekly"
    days_of_week = ["sunday"]
    hour         = 0
  }
}

# An extended test on the first of every month, at 02:00.
resource "synology_storage_smart_test_task" "extended" {
  name = "S.M.A.R.T. Extended"
  type = "extended"

  schedule = {
    frequency   = "date"
    date        = "2027-01-01"
    date_repeat = "monthly"
    hour        = 2
  }
}

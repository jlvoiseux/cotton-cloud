# A stack whose state lives in the bucket the bootstrap created, with S3
# native locking, configured only through the environment from cotton env.
terraform {
  backend "s3" {
    bucket       = "city-of-stars-tfstate"
    key          = "e2e/remote-state.tfstate"
    region       = "us-east-1"
    use_lockfile = true
  }
}

resource "terraform_data" "marker" {
  input = "stored remotely"
}

output "marker" {
  value = terraform_data.marker.output
}

terraform {
  required_providers {
    streamnative = {
      source = "streamnative/streamnative"
    }
  }
}

variable "organization" {
  type        = string
  description = "Organization with the oxia and pulsar-5.0-preview features enabled."
}

variable "instance_name" {
  type        = string
  description = "Existing non-Serverless instance using Oxia metadata."
}

variable "location" {
  type        = string
  description = "Location available to the instance's pool."
}

data "streamnative_pulsar_instance" "existing_oxia" {
  organization = var.organization
  name         = var.instance_name
}

resource "streamnative_pulsar_cluster" "preview" {
  organization    = data.streamnative_pulsar_instance.existing_oxia.organization
  instance_name   = data.streamnative_pulsar_instance.existing_oxia.name
  name            = "pulsar-50-preview"
  location        = var.location
  release_channel = "pulsar-5.0-preview"
}

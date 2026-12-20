# Shapin example — Terraform Git module sources.

module "vpc" {
  source = "git::https://github.com/terraform-aws-modules/terraform-aws-vpc.git?ref=v5.0.0"
}

# github.com shorthand
module "s3" {
  source = "github.com/terraform-aws-modules/terraform-aws-s3-bucket?ref=v4.0.0"
}

# Sub-directory and extra query parameters are kept
module "iam_user" {
  source = "git::https://github.com/terraform-aws-modules/terraform-aws-iam.git//modules/iam-user?ref=v5.30.0&depth=1"
}

# Single-line block: the tag is recorded as /* v5.0.0 */
module "vpc_inline" { source = "git::https://github.com/terraform-aws-modules/terraform-aws-vpc.git?ref=v5.0.0" }

# The port of an https:// source is kept (an ssh:// port is not: it does not
# apply to the HTTPS lookup). git.example.com does not exist: warning.
module "self_hosted" {
  source = "git::https://git.example.com:8443/platform/network.git?ref=v1.0.0"
}

# Already pinned: --update moves it (no cooldown: Git carries no dates)
module "sg" {
  source = "git::https://github.com/terraform-aws-modules/terraform-aws-security-group.git?ref=43974e94067251ee464018288aa44862d0adba22" # v5.1.0
}

# Left as is: registry modules have no SHA to pin
module "registry" {
  source  = "terraform-aws-modules/iam/aws"
  version = "5.30.0"
}

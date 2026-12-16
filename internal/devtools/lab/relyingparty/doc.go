// Package relyingparty reads a relying-party root, a Terraform root under
// test/terraform/cloud/credential-federation, so its tests can hold the
// root to its rules without Terraform or a cloud. Load parses the root's
// .tf files with hcl/v2 and Resources answers its resource and data blocks
// by type. Evaluate then evaluates the root for given inputs as Terraform
// would plan it: each variable converted to its type and held to its
// validations, every local, each block's for_each, every instance's
// top-level attributes and those of its nested blocks, and every output.
// It answers the relying parties the relying_parties output declares
// (name, credential_issuing_path, expect, grant and the rest of the
// manifest's entry), the instances by type and the outputs.
//
// What a cloud computes, such as a role's ARN, evaluates to the reference
// that names it: aws_iam_role.party["token"]'s arn is the string
// ${aws_iam_role.party["token"].arn}. A trust or a policy that names
// another resource therefore names it by that reference, which a test can
// compare. sha256 hashes its argument as Terraform does, so a hashed
// reference never equals the reference itself.
//
// # Input and output
//
// Load reads the .tf files at the top of one directory, and LoadFS those
// of a file system; nothing else does I/O. Evaluate's functions are the
// ones the relying-party roots call; a call to any other fails the
// evaluation, naming where it is.
//
// # Dependencies
//
// hashicorp/hcl/v2 for the parser, its typeexpr extension for variable
// types and its tryfunc extension for can; zclconf/go-cty for values,
// conversions and the standard functions.
package relyingparty

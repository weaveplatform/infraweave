// Command standinprovider stands in for a Terraform provider's binary in
// the archives a scenario publishes. terraform init and tofu init verify,
// unpack and record a provider without running it, so it only has to be an
// executable of the platform it is published for.
package main

import "os"

func main() {
	_, _ = os.Stderr.WriteString("This binary is no Terraform provider.\n")
	os.Exit(1)
}

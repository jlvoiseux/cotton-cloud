// Command cotton is Cotton Cloud: a local AWS for EKS clusters and the managed
// services around them, driven by OpenTofu through the AWS API.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "cotton: being rebuilt, see the rework plan")
	os.Exit(1)
}

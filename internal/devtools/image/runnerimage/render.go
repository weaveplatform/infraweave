package runnerimage

import (
	"fmt"
	"regexp"
)

var (
	alpineBase = regexp.MustCompile(`(?m)^FROM alpine:[^\n]+`)
	// imageVersion keeps the label's prefix in group 1: the version label
	// is replaced, not the text before it. The unescaped dot matches as
	// the rendered Dockerfiles were always matched.
	imageVersion   = regexp.MustCompile(`(image.version=")[0-9.]+`)
	terraformZip   = regexp.MustCompile(`terraform_[0-9.]+_linux_`)
	tofuZip        = regexp.MustCompile(`tofu_[0-9.]+_linux_`)
	hashicorpPath  = regexp.MustCompile(`releases.hashicorp.com/terraform/[0-9.]+/`)
	githubDownload = regexp.MustCompile(`/download/v[0-9.]+/`)
	pulumiArchive  = regexp.MustCompile(`pulumi-v[0-9.]+-linux`)
	zipSum         = map[string]*regexp.Regexp{
		"amd64": regexp.MustCompile(`(amd64\) sum=)[a-f0-9]+`),
		"arm64": regexp.MustCompile(`(arm64\) sum=)[a-f0-9]+`),
	}
	// pulumiSum is keyed by Docker's architecture; the release files name
	// amd64 x64.
	pulumiSum = map[string]*regexp.Regexp{
		"x64":   regexp.MustCompile(`(amd64\) arch=x64; sum=)[a-f0-9]+`),
		"arm64": regexp.MustCompile(`(arm64\) arch=arm64; sum=)[a-f0-9]+`),
	}
)

// Render is dockerfile, kind's Dockerfile, with the pins of in and tool
// written into it: the base image of every kind but test-support, which
// is built from scratch, and the version, download paths and both
// architectures' checksums of Terraform, OpenTofu and Pulumi. tool is nil
// for test-support. A checksum tool does not list is refused, since an
// empty one would install whatever the download serves.
func Render(kind, dockerfile string, in Inputs, tool *Tool) (string, error) {
	after := dockerfile
	if tool == nil && (kind == "terraform" || kind == "opentofu" || kind == "pulumi") {
		return "", fmt.Errorf("%w: versions.json has no %s", ErrRunnerImage, kind)
	}
	if kind != testSupport {
		after = alpineBase.ReplaceAllLiteralString(after, "FROM "+in.Base)
	}
	switch kind {
	case "terraform", "opentofu":
		binary, zip := "terraform", terraformZip
		if kind == "opentofu" {
			binary, zip = "tofu", tofuZip
		}
		after = imageVersion.ReplaceAllString(after, "${1}"+tool.Version)
		after = zip.ReplaceAllLiteralString(after, binary+"_"+tool.Version+"_linux_")
		if kind == "terraform" {
			after = hashicorpPath.ReplaceAllLiteralString(after, "releases.hashicorp.com/terraform/"+tool.Version+"/")
		} else {
			after = githubDownload.ReplaceAllLiteralString(after, "/download/v"+tool.Version+"/")
		}
		for _, arch := range []string{"amd64", "arm64"} {
			sum, err := checksum(kind, tool, binary+"_"+tool.Version+"_linux_"+arch+".zip")
			if err != nil {
				return "", err
			}
			after = zipSum[arch].ReplaceAllString(after, "${1}"+sum)
		}
	case "pulumi":
		after = pulumiArchive.ReplaceAllLiteralString(after, "pulumi-v"+tool.Version+"-linux")
		after = githubDownload.ReplaceAllLiteralString(after, "/download/v"+tool.Version+"/")
		for _, upstream := range []string{"x64", "arm64"} {
			sum, err := checksum(kind, tool, "pulumi-v"+tool.Version+"-linux-"+upstream+".tar.gz")
			if err != nil {
				return "", err
			}
			after = pulumiSum[upstream].ReplaceAllString(after, "${1}"+sum)
		}
	}
	return after, nil
}

// checksum is tool's SHA-256 of file.
func checksum(kind string, tool *Tool, file string) (string, error) {
	sum, ok := tool.SHA256[file]
	if !ok {
		return "", fmt.Errorf("%w: %s %s lists no SHA-256 of %s", ErrRunnerImage, kind, tool.Version, file)
	}
	return sum, nil
}

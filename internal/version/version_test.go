package version

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestVersionMatchesReadme(t *testing.T) {
	if !regexp.MustCompile(`^v\d+\.\d+\.\d+(alpha|beta|rc\d*)?$`).MatchString(Version) {
		t.Errorf("Version=%q is not a release tag", Version)
	}
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), Version) {
		t.Errorf("README.md does not mention %s", Version)
	}
}

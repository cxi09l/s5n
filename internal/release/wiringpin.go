package release

import (
	"fmt"
	"regexp"
	"strings"
)

// versionTag is an s5n image tag a release published; anything else is a local build.
var versionTag = regexp.MustCompile(`^v?(\d+\.\d+\.)\d+`)

// CheckWiringPin refuses a wiring.image.tag from another release line than
// appVersion's, as the chart's s5n.image does. The chart refuses it only at the
// render, which is after an update has stopped the apps it copies.
func CheckWiringPin(appVersion string, values map[string]any) error {
	wiring, _ := values["wiring"].(map[string]any)
	image, _ := wiring["image"].(map[string]any)
	tag, _ := image["tag"].(string)
	pinned, chart := versionTag.FindStringSubmatch(tag), versionTag.FindStringSubmatch(appVersion)
	if pinned == nil || chart == nil || pinned[1] == chart[1] {
		return nil
	}
	return fmt.Errorf("wiring.image.tag: s5n %s can't run with chart %s. Remove the pin, or pin a %sx release",
		tag, strings.TrimPrefix(appVersion, "v"), chart[1])
}

package version

import (
	"encoding/json"
	"testing"
)

func TestProductVersionDoesNotReplaceCompatibilityVersion(t *testing.T) {
	previous := productVersion
	defer func() { productVersion = previous }()
	for _, release := range []string{"", "v1.5.1-rc.1"} {
		productVersion = release
		data, err := json.Marshal(Get())
		if err != nil {
			t.Fatal(err)
		}
		var info map[string]interface{}
		if err := json.Unmarshal(data, &info); err != nil {
			t.Fatal(err)
		}
		if info["gitVersion"] != gitVersion {
			t.Fatal(info)
		}
		value, ok := info["productVersion"]
		if ok != (release != "") || ok && value != release {
			t.Fatal(info)
		}
	}
}

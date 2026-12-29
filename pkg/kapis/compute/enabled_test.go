package compute

import (
	"testing"

	"github.com/emicklei/go-restful/v3"
)

func TestComputeSwitch(t *testing.T) {
	for _, value := range []string{"", "true", "false"} {
		t.Setenv("DOUHENG_COMPUTE_ENABLED", value)
		c := restful.NewContainer()
		Register(c, nil, nil)
		routes := c.RegisteredWebServices()[0].Routes()
		if value == "false" && len(routes) != 7 {
			t.Fatal(routes)
		}
		for _, path := range []string{"/operations", "/operations-health", "/operations-events", "/maintenance-history", "/maintenance/{node}", "/diagnoses/{project}/{pod}", "/pools", "/tasks"} {
			found := false
			for _, r := range routes {
				if r.Path == "/kapis/"+group+"/v1alpha1"+path {
					found = true
				}
			}
			if found != (value != "false" || (path != "/pools" && path != "/tasks")) {
				t.Errorf("%s %s: %v", value, path, routes[0].Path)
			}
		}
	}
}

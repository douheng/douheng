// Package computeagent defines the wire format shared by the read-only collector and API.
package computeagent

import "time"

type NPUCard struct {
	Serial   string `json:"serial,omitempty"`
	Verified bool   `json:"verified,omitempty"`
	Conflict bool   `json:"conflict,omitempty"`
}
type Report struct {
	NPU            map[string]NPUCard `json:"npu,omitempty"`
	At             time.Time          `json:"at"`
	Allocations    []Allocation       `json:"allocations"`
	Processes      []Process          `json:"processes"`
	Kubelet        bool               `json:"kubelet"`
	AscendConflict bool               `json:"ascendConflict,omitempty"`
	Ascend         map[string]bool    `json:"ascend,omitempty"`
	NVIDIA         bool               `json:"nvidia"`
}
type Allocation struct {
	Waiting   bool   `json:"waiting,omitempty"`
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	Container string `json:"container"`
	DeviceID  string `json:"deviceID,omitempty"`
	UUID      string `json:"uuid"`
}
type Process struct {
	DeviceID    string      `json:"deviceID,omitempty"`
	UUID        string      `json:"uuid"`
	PID         int         `json:"pid"`
	Name        string      `json:"name"`
	MemoryMiB   *int64      `json:"memoryMiB"`
	ContainerID string      `json:"containerID,omitempty"`
	Owner       *Allocation `json:"owner,omitempty"`
}

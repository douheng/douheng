package cardusage

import (
	"encoding/json"
	v1 "k8s.io/api/core/v1"
)

// HAMiSlots recognises a verified NVIDIA logical capacity. A stale annotation
// alone must not turn ordinary GPUs into shared resources after plugin removal.
func HAMiSlots(n *v1.Node) bool {
	raw := n.Annotations["hami.io/node-nvidia-register"]
	if raw == "" {
		return false
	}
	capacity, ok := n.Status.Capacity["nvidia.com/gpu"]
	if !ok {
		capacity = n.Status.Allocatable["nvidia.com/gpu"]
	}
	var cards []struct {
		ID    string `json:"id"`
		Count int32  `json:"count"`
	}
	if json.Unmarshal([]byte(raw), &cards) != nil || len(cards) == 0 {
		return false
	}
	seen := map[string]bool{}
	var total int64
	for _, c := range cards {
		if c.ID == "" || seen[c.ID] || c.Count < 1 {
			return false
		}
		seen[c.ID] = true
		total += int64(c.Count)
	}
	return total > int64(len(cards)) && total == capacity.Value()
}

package v1alpha3

import (
	"math"
	"sort"
	"strings"

	model "kubesphere.io/kubesphere/pkg/models/monitoring"
)

type cardWindow struct {
	ID    string  `json:"id"`
	UUID  string  `json:"uuid,omitempty"`
	Count int     `json:"count"`
	Total float64 `json:"total"`
	Last  bool    `json:"last"`
}
type deviceWindow struct {
	Cards   []*cardWindow            `json:"cards"`
	Points  []map[string]interface{} `json:"points"`
	Partial bool                     `json:"partial"`
}
type trendBucket struct {
	util, used, memory, temperature, power float64
	count, temperatures, watts, devices    int
}

// Reduce only overview queries. Preserve missing samples, paired memory
// readings, partition exclusions and distinct device identities.
func deviceSummary(res model.Metrics, kind string, start, end, step int64) deviceWindow {
	out := deviceWindow{Cards: []*cardWindow{}, Points: []map[string]interface{}{}}
	index := "id"
	if kind == "gpu" {
		index = "gpu"
	}
	type series struct {
		uuid     string
		conflict bool
		values   map[string]map[int64]float64
	}
	cards := map[string]*series{}
	prefix := "device_" + kind + "_"
	for _, metric := range res.Results {
		if metric.Error != "" {
			out.Partial = true
		}
		if !strings.HasPrefix(metric.MetricName, prefix) {
			continue
		}
		field := strings.TrimPrefix(metric.MetricName, prefix)
		for _, row := range metric.MetricValues {
			l := row.Metadata
			if l["node"] == "" || l[index] == "" || l["GPU_I_ID"] != "" {
				continue
			}
			id := l["node"] + "/" + strings.ToUpper(kind) + "/" + l[index] + "/"
			c := cards[id]
			if c == nil {
				c = &series{values: map[string]map[int64]float64{}}
				cards[id] = c
			}
			if uuid := l["UUID"]; uuid != "" {
				if c.uuid != "" && c.uuid != uuid {
					c.conflict = true
				}
				c.uuid = uuid
			}
			samples := map[int64]float64{}
			for _, p := range row.Series {
				t, v := int64(p[0]), p[1]
				if t >= start && t <= end && (t-start)%step == 0 && !math.IsNaN(v) && !math.IsInf(v, 0) {
					samples[t] = v
				}
			}
			c.values[field] = samples
		}
	}
	buckets := map[int64]*trendBucket{}
	for t := start; t <= end; t += step {
		buckets[t] = &trendBucket{}
	}
	for id, c := range cards {
		if c.conflict {
			out.Partial = true
			continue
		}
		card := &cardWindow{ID: id, UUID: c.uuid}
		out.Cards = append(out.Cards, card)
		seen := map[int64]bool{}
		for key, samples := range c.values {
			for t, v := range samples {
				b := buckets[t]
				if !seen[t] {
					b.devices++
					seen[t] = true
				}
				switch key {
				case "utilization":
					if v >= 0 && v <= 100 {
						b.util += v
						b.count++
						card.Count++
						card.Total += v
						card.Last = card.Last || t == end
					}
				case "memory_used_bytes":
					if total := c.values["memory_total_bytes"][t]; total > 0 && v >= 0 && v <= total {
						b.used += v
						b.memory += total
					}
				case "temperature":
					if b.temperatures == 0 || v > b.temperature {
						b.temperature = v
					}
					b.temperatures++
				case "power_watts":
					b.power += v
					b.watts++
				}
			}
		}
	}
	sort.Slice(out.Cards, func(i, j int) bool { return out.Cards[i].ID < out.Cards[j].ID })
	for t := start; t <= end; t += step {
		b := buckets[t]
		p := map[string]interface{}{"time": t, "utilization": nil, "memory": nil, "temperature": nil, "power": nil}
		if b.count > 0 {
			p["utilization"] = b.util / float64(b.count)
		}
		if b.memory > 0 {
			p["memory"] = 100 * b.used / b.memory
		}
		if b.temperatures > 0 {
			p["temperature"] = b.temperature
		}
		if b.watts > 0 && b.watts == b.devices {
			p["power"] = b.power
		}
		out.Points = append(out.Points, p)
	}
	return out
}

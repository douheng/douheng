package prometheus

import (
	"context"
	"github.com/prometheus/common/model"
	"time"
)

// Keep workload labels out of the public device metrics. timestamp returns
// the scrape time (an instant vector's own timestamp is the evaluation time).
const npuInventoryQuery = `timestamp(label_replace(
 {__name__=~"npu_container_info|npu_chip_info_serial_number",node!=""} == 1,
 "dh_metric", "$1", "__name__", "(.+)"
)) > time() - 90`

func (p prometheus) NPUInventory(ctx context.Context) (model.Vector, error) {
	v, _, err := p.client.Query(ctx, npuInventoryQuery, time.Now())
	if err != nil {
		return nil, err
	}
	rows, _ := v.(model.Vector)
	return rows, nil
}

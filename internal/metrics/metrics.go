package metrics

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/routellm/routellm/internal/admission"
	"github.com/routellm/routellm/internal/store"
	"github.com/routellm/routellm/internal/sysinfo"
)

// WritePrometheus writes a clean Prometheus exposition payload without external dependencies.
func WritePrometheus(w http.ResponseWriter, adm *admission.Manager, st *store.Store, snapSys ...*sysinfo.Snapshot) {
	var b strings.Builder
	b.WriteString("# HELP routellm_group_active Active inference slots reserved per backend group.\n")
	b.WriteString("# TYPE routellm_group_active gauge\n")
	for _, gs := range adm.Status() {
		fmt.Fprintf(&b, "routellm_group_active{group=%q} %d\n", gs.ID, gs.Active)
		fmt.Fprintf(&b, "routellm_group_capacity{group=%q} %d\n", gs.ID, gs.Capacity)
		fmt.Fprintf(&b, "routellm_group_queued{group=%q} %d\n", gs.ID, gs.Queued)
		fmt.Fprintf(&b, "routellm_group_max_queue{group=%q} %d\n", gs.ID, gs.MaxQueue)
		fmt.Fprintf(&b, "routellm_group_consecutive_failures{group=%q} %d\n", gs.ID, gs.ConsecFails)
		cb := 0
		if gs.CircuitOpen {
			cb = 1
		}
		fmt.Fprintf(&b, "routellm_group_circuit_open{group=%q} %d\n", gs.ID, cb)
	}

	if len(snapSys) > 0 && snapSys[0] != nil {
		ss := snapSys[0]
		b.WriteString("# HELP routellm_host_cpu_pct Host CPU utilization percentage.\n")
		b.WriteString("# TYPE routellm_host_cpu_pct gauge\n")
		fmt.Fprintf(&b, "routellm_host_cpu_pct %.2f\n", ss.System.CPUPct)
		fmt.Fprintf(&b, "routellm_host_mem_used_mib %d\n", ss.System.MemUsedMiB)
		fmt.Fprintf(&b, "routellm_host_mem_total_mib %d\n", ss.System.MemTotalMiB)
		fmt.Fprintf(&b, "routellm_gpu_total_power_w %.2f\n", ss.TotalPowerW)
		for _, g := range ss.GPUs {
			fmt.Fprintf(&b, "routellm_gpu_temp_c{gpu=%q,uuid=%q} %d\n", g.Name, g.UUID, g.TempC)
			fmt.Fprintf(&b, "routellm_gpu_power_w{gpu=%q,uuid=%q} %.2f\n", g.Name, g.UUID, g.PowerW)
			fmt.Fprintf(&b, "routellm_gpu_util_pct{gpu=%q,uuid=%q} %d\n", g.Name, g.UUID, g.UtilPct)
			fmt.Fprintf(&b, "routellm_gpu_mem_used_mib{gpu=%q,uuid=%q} %d\n", g.Name, g.UUID, g.MemUsedMiB)
			fmt.Fprintf(&b, "routellm_gpu_mem_total_mib{gpu=%q,uuid=%q} %d\n", g.Name, g.UUID, g.MemTotalMiB)
		}
	}

	ok, dropped, _ := st.Health()
	okVal := 0
	if ok {
		okVal = 1
	}
	b.WriteString("# HELP routellm_storage_ok SQLite persistence health (1=ok, 0=degraded).\n")
	b.WriteString("# TYPE routellm_storage_ok gauge\n")
	fmt.Fprintf(&b, "routellm_storage_ok %d\n", okVal)
	b.WriteString("# HELP routellm_log_dropped_total Dropped async telemetry records due to full queue.\n")
	b.WriteString("# TYPE routellm_log_dropped_total counter\n")
	fmt.Fprintf(&b, "routellm_log_dropped_total %d\n", dropped)

	if sum, err := st.ComputeStats(store.RequestFilter{}); err == nil {
		b.WriteString("# HELP routellm_requests_total Total persisted logical requests.\n")
		b.WriteString("# TYPE routellm_requests_total counter\n")
		fmt.Fprintf(&b, "routellm_requests_total %d\n", sum.TotalRequests)
		fmt.Fprintf(&b, "routellm_tokens_input_total %d\n", sum.InputTokens)
		fmt.Fprintf(&b, "routellm_tokens_output_total %d\n", sum.OutputTokens)
		fmt.Fprintf(&b, "routellm_tokens_cached_total %d\n", sum.CachedTokens)
	}

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}

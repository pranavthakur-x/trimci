package probe

import "strings"

// StartSamplerScript is a zero-network-egress POSIX background CPU & RAM sampler reading `/proc/stat`
// and `/proc/meminfo` once per second into `$RUNNER_TEMP` (no external binaries, curl, or sockets).
const StartSamplerScript = `LOG_FILE="${RUNNER_TEMP:-/tmp}/trimci_probe_samples.txt"
PID_FILE="${RUNNER_TEMP:-/tmp}/trimci_probe.pid"
: > "$LOG_FILE"
if [ -r /proc/stat ] && [ -r /proc/meminfo ]; then
  (
    prev_total=0
    prev_idle=0
    while :; do
      read -r _ u n s id io irq sirq st _ < /proc/stat || break
      total=$((u + n + s + id + io + irq + sirq + st))
      dt=$((total - prev_total))
      didle=$((id + io - prev_idle))
      if [ "$prev_total" -gt 0 ] && [ "$dt" -gt 0 ]; then
        cpu=$(( (100 * (dt - didle)) / dt ))
        mem_total_kb=$(awk '/^MemTotal:/ {print $2}' /proc/meminfo)
        mem_avail_kb=$(awk '/^MemAvailable:/ {print $2}' /proc/meminfo)
        used_mb=$(( (mem_total_kb - mem_avail_kb) / 1024 ))
        total_mb=$(( mem_total_kb / 1024 ))
        printf "%d %d %d\n" "$cpu" "$used_mb" "$total_mb" >> "$LOG_FILE"
      fi
      prev_total=$total
      prev_idle=$((id + io))
      sleep 1
    done
  ) >/dev/null 2>&1 &
  echo "$!" > "$PID_FILE"
fi`

// EmitSummaryScript terminates the background sampler and emits a single structured `TRIMCI_METRICS={...}`
// line to standard GitHub Actions job logs (parsed zero-disk by `internal/logparser`).
const EmitSummaryScript = `LOG_FILE="${RUNNER_TEMP:-/tmp}/trimci_probe_samples.txt"
PID_FILE="${RUNNER_TEMP:-/tmp}/trimci_probe.pid"
if [ -f "$PID_FILE" ]; then
  kill "$(cat "$PID_FILE")" 2>/dev/null || true
  rm -f "$PID_FILE"
fi
if [ -s "$LOG_FILE" ]; then
  awk '
    {
      n++
      cpu[n] = $1
      if ($1 > peak_cpu) peak_cpu = $1
      if ($2 > peak_ram) peak_ram = $2
      total_ram = $3
    }
    END {
      if (n > 0) {
        for (i = 1; i <= n; i++) {
          for (j = i + 1; j <= n; j++) {
            if (cpu[i] > cpu[j]) { t = cpu[i]; cpu[i] = cpu[j]; cpu[j] = t }
          }
        }
        p95_idx = int((n * 95 + 99) / 100)
        if (p95_idx < 1) p95_idx = 1
        if (p95_idx > n) p95_idx = n
        printf "TRIMCI_METRICS={\"peak_cpu_pct\":%.1f,\"p95_cpu_pct\":%.1f,\"peak_ram_mb\":%d,\"total_ram_mb\":%d}\n", peak_cpu, cpu[p95_idx], peak_ram, total_ram
      }
    }
  ' "$LOG_FILE"
fi`

// GenerateZeroEgressProbeStepsYAML returns a drop-in 2-step GitHub Actions YAML snippet (indented 6 spaces
// for direct paste under `steps:`) enabling Tier-2 `OVERSIZED_RUNNER_RIGHTSIZE` precision with 0 network egress.
func GenerateZeroEgressProbeStepsYAML() string {
	var b strings.Builder
	b.WriteString("      - name: Start TrimCI Zero-Egress CPU/RAM Probe\n")
	b.WriteString("        shell: bash\n")
	b.WriteString("        run: |\n")
	for _, line := range strings.Split(StartSamplerScript, "\n") {
		b.WriteString("          " + line + "\n")
	}
	b.WriteString("\n")
	b.WriteString("      # ... [your existing build / test steps run here] ...\n\n")
	b.WriteString("      - name: Emit TrimCI Zero-Egress Telemetry Summary\n")
	b.WriteString("        if: always()\n")
	b.WriteString("        shell: bash\n")
	b.WriteString("        run: |\n")
	for _, line := range strings.Split(EmitSummaryScript, "\n") {
		b.WriteString("          " + line + "\n")
	}
	return b.String()
}
